// metis-l1-sync maintains a contiguous offline-verifiable archive of finalized
// source updates. Each file is the commit record for one successful observation.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/internal/cli"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source"
)

type options struct {
	source, archive, references string
	count                       int
	verify                      bool
	interval                    time.Duration
}

func run(ctx context.Context, o options) error {
	if o.archive == "" || o.interval <= 0 || o.count < 0 {
		return errors.New("archive, nonnegative count and positive poll interval required")
	}
	auth, err := jsonfile.Read[l1source.Authority](filepath.Join(o.source, "authority.json"))
	if err != nil {
		return err
	}
	genesis, err := jsonfile.Read[l1source.Evidence](filepath.Join(o.source, "evidence.json"))
	if err != nil {
		return err
	}
	parent, err := l1source.Authenticate(auth, genesis)
	if err != nil {
		return err
	}
	if !o.verify {
		lock, err := lockArchive(o.archive)
		if err != nil {
			return err
		}
		defer func() { _ = lock.Close() }()
	}
	dir, err := os.Open(o.archive)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if _, err = os.Stat(filepath.Join(o.archive, "conflict.json")); err == nil {
		return l1source.ErrFinalityConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tips, observed, err := restore(o, dir, auth, parent)
	if err != nil {
		return err
	}
	parent = tips[len(tips)-1]
	if !o.verify && (o.count == 0 || len(tips)-1 < o.count) {
		parent, err = follow(ctx, o, dir, auth, tips, observed)
		if err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(parent)
}

func lockArchive(archive string) (*flock.Flock, error) {
	if err := os.MkdirAll(archive, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(archive, ".collector.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, errors.New("another collector is writing this archive")
	}
	return lock, nil
}

const historySuffix = ".history.json"

func historyPath(dir string, index int) string {
	return filepath.Join(dir, fmt.Sprintf("%06d%s", index, historySuffix))
}

// The latest Beacon-only successor is conflict evidence even though it
// does not advance the published cursor or count as an UPDATE.
func observedPath(dir string, index int) string {
	return filepath.Join(dir, fmt.Sprintf("%06d.observed.json", index))
}

func readObserved(dir string, index int, auth l1source.Authority, parent l1source.Anchor) (*l1source.History, error) {
	h, err := jsonfile.Read[l1source.History](observedPath(dir, index))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	child, err := h.Successor(auth, parent)
	if err != nil && !errors.Is(err, l1source.ErrNotSuccessor) {
		return nil, fmt.Errorf("invalid retained Beacon observation: %w", err)
	}
	if err == nil || child.BeaconSlot <= parent.BeaconSlot {
		return nil, errors.New("retained observation must advance only the Beacon slot")
	}
	return &h, nil
}

func restore(o options, dir *os.File, auth l1source.Authority, genesis l1source.Anchor) ([]l1source.Anchor, *l1source.History, error) {
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, nil, err
	}
	var count int
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), historySuffix) {
			count++
		}
	}
	if o.count != 0 && count < o.count && o.verify {
		return nil, nil, errors.New("archive shorter than requested count")
	}
	if o.count != 0 {
		count = min(count, o.count)
	}
	tips := []l1source.Anchor{genesis}
	for i := 1; i <= count; i++ {
		h, err := jsonfile.Read[l1source.History](historyPath(o.archive, i))
		if err != nil {
			return nil, nil, err
		}
		prev := tips[len(tips)-1]
		parent, err := h.Successor(auth, prev)
		if err != nil {
			return nil, nil, fmt.Errorf("archive %d: %w", i, err)
		}
		observed, err := readObserved(o.archive, i-1, auth, prev)
		if err != nil {
			return nil, nil, err
		}
		if observed != nil {
			if _, err = h.CompareInterval(observed); err != nil {
				return nil, nil, err
			}
		}
		tips = append(tips, parent)
	}
	observed, err := readObserved(o.archive, count, auth, tips[count])
	return tips, observed, err
}

// A lagging observation can still contradict the chain we already archived.
func checkArchived(dir string, tips []l1source.Anchor, child l1source.Anchor) error {
	if child.BeaconSlot >= tips[len(tips)-1].BeaconSlot {
		return nil // Collect already compared this endpoint with the archive tip.
	}
	i, exact := slices.BinarySearchFunc(tips, child.BeaconSlot, func(a l1source.Anchor, slot uint64) int {
		return cmp.Compare(a.BeaconSlot, slot)
	})
	if exact || i == 0 {
		_, err := child.CompareFinalized(tips[i])
		return err
	}
	h, err := jsonfile.Read[l1source.History](historyPath(dir, i))
	if err != nil {
		return err
	}
	if !h.Contains(child) {
		return l1source.ErrFinalityConflict
	}
	return nil
}

// Reconcile one live sample with the retained, authenticated Beacon interval.
func retainObservation(dir *os.File, index int, parent, child l1source.Anchor, observed, h *l1source.History, sampleErr error) (*l1source.History, error) {
	if h == nil || child.BeaconSlot <= parent.BeaconSlot {
		return observed, sampleErr
	}
	order := 1
	if observed != nil {
		if sampleErr != nil {
			if _, err := observed.CheckEndpoint(child); err != nil {
				return observed, err
			}
			return observed, sampleErr
		}
		var err error
		if order, err = h.CompareInterval(observed); err != nil {
			return observed, err
		}
	}
	if sampleErr == nil && order > 0 && child.Number == parent.Number {
		return h, save(observedPath(dir.Name(), index), h, dir, os.Rename)
	}
	return observed, sampleErr
}

func follow(ctx context.Context, o options, dir *os.File, auth l1source.Authority, tips []l1source.Anchor, observed *l1source.History) (l1source.Anchor, error) {
	parent := tips[len(tips)-1]
	source, reference, err := l1source.ReadReferences(o.references)
	if err != nil {
		return parent, err
	}
	for o.count == 0 || len(tips)-1 < o.count {
		h, child, err := source.Collect(ctx, auth, parent)
		if err == nil && h != nil {
			err = checkArchived(o.archive, tips, child)
		}
		observed, err = retainObservation(dir, len(tips)-1, parent, child, observed, h, err)
		if errors.Is(err, l1source.ErrFinalityConflict) {
			writeErr := save(filepath.Join(o.archive, "conflict.json"), h, dir, os.Link)
			return parent, errors.Join(err, writeErr)
		}
		if err != nil {
			return parent, err
		}
		if h == nil || child.Number <= parent.Number {
			if err := waitForPoll(ctx, o.interval); err != nil {
				return parent, err
			}
			continue
		}
		if err = confirmReference(ctx, reference, child, o.interval); err != nil {
			return parent, err
		}
		if err = save(historyPath(o.archive, len(tips)), h, dir, os.Link); err != nil {
			return parent, err
		}
		tips = append(tips, child)
		parent = child
		observed = nil
	}
	return parent, nil
}

// The serving client can finalize before the reference pair. Keep the exact
// candidate while waiting, and never advance the durable cursor on disagreement.
func confirmReference(ctx context.Context, reference l1source.Reference, child l1source.Anchor, interval time.Duration) error {
	for {
		err := reference.Confirm(ctx, child)
		if !errors.Is(err, l1source.ErrReferencePending) {
			return err
		}
		if err := waitForPoll(ctx, interval); err != nil {
			return err
		}
	}
}

func waitForPoll(ctx context.Context, interval time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(interval):
		return nil
	}
}

func save(path string, h *l1source.History, dir *os.File, install func(string, string) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(h)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := install(f.Name(), path); err != nil {
		return err
	}
	return dir.Sync()
}
func main() {
	cmd := &cobra.Command{Use: "metis-l1-sync", Short: "Collect or verify authenticated L1 source history", Args: cobra.NoArgs}
	flags := cmd.Flags()
	var o options
	flags.StringVar(&o.source, "source", "spec/genesis", "trusted Genesis source")
	flags.StringVar(&o.references, "references", "build/l1/sources.json", "independent CL/EL pairs")
	flags.StringVar(&o.archive, "archive", "", "source history directory")
	flags.IntVar(&o.count, "count", 0, "stop after this many total archived updates")
	flags.BoolVar(&o.verify, "verify", false, "verify archived history offline")
	flags.DurationVar(&o.interval, "interval", 3*time.Second, "poll interval")

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	cmd.SetContext(ctx)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error { return run(cmd.Context(), o) }
	cli.Execute(cmd)
}

// metis-da builds committed Replay DA and serves immutable Prepared artifacts.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/da"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/cli"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source"
	metisnode "github.com/metisl2/metis/node"
	"github.com/metisl2/metis/protocol"
)

func serve(ctx context.Context, a *da.Archive, addr string, output io.Writer) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /batches", func(w http.ResponseWriter, r *http.Request) {
		var after uint64
		if value := r.URL.Query().Get("after"); value != "" {
			var err error
			after, err = strconv.ParseUint(value, 10, 64)
			if err != nil {
				http.Error(w, "invalid cursor", 400)
				return
			}
		}
		ids, err := a.List(after)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = json.NewEncoder(w).Encode(ids)
	})
	mux.HandleFunc("GET /batches/{id}", func(w http.ResponseWriter, r *http.Request) {
		var id common.Hash
		if err := id.UnmarshalText([]byte(r.PathValue("id"))); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		p, err := a.Get(id)
		if err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	})
	mux.HandleFunc("GET /batches/{id}/blobs/{index}", func(w http.ResponseWriter, r *http.Request) {
		var id common.Hash
		i, err := strconv.ParseUint(r.PathValue("index"), 10, 32)
		if err != nil || id.UnmarshalText([]byte(r.PathValue("id"))) != nil {
			http.Error(w, "invalid blob reference", 400)
			return
		}
		b, err := a.Blob(id, uint32(i))
		if err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(b[:])
	})
	s := http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(output, ln.Addr()); err != nil {
		_ = ln.Close()
		return err
	}
	shutdown := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		shutdown <- errors.Join(s.Shutdown(drain), s.Close())
	})
	err = s.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	if !stop() {
		err = errors.Join(err, <-shutdown)
	}
	return err
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root := &cobra.Command{Use: "metis-da"}
	root.SetContext(ctx)
	flags := root.PersistentFlags()
	db := flags.String("archive", "", "Prepared archive directory")
	source := flags.String("network", "", "approved Genesis network directory")
	dir := flags.String("datadir", "", "jointly installed CL/EL database directory")
	prepare := &cobra.Command{Use: "prepare", Args: cobra.NoArgs}
	through := prepare.Flags().Uint64("through", 0, "last installed height to prepare")
	settlement := prepare.Flags().String("route", "", "approved Ethereum deployment and reference CL/EL endpoints")
	next := prepare.Flags().Bool("next", false, "prepare only the first batch after the current Accepted anchor")
	plain := prepare.Flags().Bool("none", false, "encode uncompressed NONE segments")
	duration := prepare.Flags().Duration("duration", time.Minute, "maximum collecting time per batch")
	prepare.RunE = func(cmd *cobra.Command, args []string) error {
		return prepareInstalled(cmd.Context(), *db, *dir, *source, *settlement, *through, *duration, !*plain, *next)
	}
	server := &cobra.Command{Use: "serve", Args: cobra.NoArgs}
	addr := server.Flags().String("listen", "127.0.0.1:8080", "Prepared read API address")
	server.RunE = func(cmd *cobra.Command, _ []string) error {
		if *db == "" {
			return errors.New("archive required")
		}
		a, err := da.OpenArchive(*db, true)
		if err != nil {
			return err
		}
		defer func() { _ = a.Close() }()
		return serve(cmd.Context(), a, *addr, cmd.OutOrStdout())
	}
	imp := &cobra.Command{Use: "import DIRECTORY", Args: cobra.ExactArgs(1), Short: "Verify and install a retrieved manifest.json and ordered N.blob files"}
	history := imp.Flags().String("history", "", "independent directory of optional H.history.json evidence")
	imp.RunE = func(cmd *cobra.Command, args []string) error {
		err := importBatch(cmd.Context(), *dir, *source, *history, args[0])
		if mismatch, ok := errors.AsType[da.BlobMismatch](err); ok {
			_, _ = fmt.Fprintln(os.Stdout, int(mismatch))
			os.Exit(3)
		}
		if errors.Is(err, errCandidate) {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return err
	}
	mirror := &cobra.Command{Use: "fetch-blob VERSIONED_HASH URL...", Args: cobra.MinimumNArgs(2), Short: "Read the first matching original Blob from the supplied mirrors"}
	mirror.RunE = func(cmd *cobra.Command, args []string) error {
		err := fetchBlob(cmd.Context(), args, os.Stdout)
		if errors.Is(err, errInvalidMirrorBlob) {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return err
	}
	root.AddCommand(rangeCommand(db, dir, source), prepare, server, imp, publishCommand(), publicationStatusCommand(), followCommand(db, source), mirror)
	cli.Execute(root)
}

func prepareInstalled(ctx context.Context, db, dir, source, settlement string, through uint64, duration time.Duration, compress, next bool) error {
	if db == "" || dir == "" || through == 0 {
		return errors.New("archive, datadir and through required")
	}
	img, err := genesis.BuildApproved(source, "contracts/out")
	if err != nil {
		return err
	}
	n, err := metisnode.OpenNode(dir, img)
	if err != nil {
		return err
	}
	defer func() { _ = n.Close() }()
	a, err := da.OpenArchive(db, false)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	domain := protocol.BlockIDDomain(img.ConsensusProfile().BlockDomain)
	profile, anchor, err := settlementRoute(ctx, settlement, source, img.ConsensusProfile().Instance, a, n.Records().InstalledHeadAt)
	if err != nil {
		return err
	}
	parent := anchor
	if !next {
		parent, err = a.CoveredHead(anchor, profile, domain, n.Records().InstalledHeadAt)
		if err != nil {
			return err
		}
	}
	if through > n.Head().H {
		return errors.New("requested range is not committed")
	}
	for parent.H < through {
		p, err := a.Collect(ctx, parent, profile, domain, da.CollectionPolicy{Through: through, MaxWait: duration, Compress: compress}, func(_ context.Context, h uint64) ([]byte, error) { return n.Records().InstalledRecord(h) })
		if err != nil {
			return err
		}
		parent, err = n.Records().InstalledHeadAt(p.Manifest.EndHeight)
		if err != nil {
			return err
		}
		if err = json.NewEncoder(os.Stdout).Encode(p); err != nil {
			return err
		}
		if next {
			break
		}
	}
	return nil
}

var errCandidate = errors.New("batch rejected or missing replay input")

func importBatch(ctx context.Context, dir, source, history, path string) error {
	if dir == "" {
		return errors.New("datadir required")
	}
	img, err := genesis.BuildApproved(source, "contracts/out")
	if err != nil {
		return err
	}
	m, records, err := readBatch(path, protocol.BlockIDDomain(img.ConsensusProfile().BlockDomain))
	if err != nil {
		return errors.Join(errCandidate, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "genesis")); errors.Is(err, os.ErrNotExist) {
		if err = img.Install(dir); err != nil {
			return err
		}
	}
	n, err := metisnode.OpenNode(dir, img)
	if err != nil {
		return err
	}
	defer func() { _ = n.Close() }()
	return installRecords(ctx, n, history, m, records, os.Stdout)
}

func installRecords(ctx context.Context, n *metisnode.Node, history string, m da.BatchManifest, records [][]byte, verified io.Writer) error {
	if base, ok := n.SnapshotHead(); ok && m.StartHeight <= base.H {
		return fmt.Errorf("%w: batch requires replay at or before snapshot base H%d", errCandidate, base.H)
	}
	output := json.NewEncoder(verified)
	for i, b := range records {
		h := m.StartHeight + uint64(i)
		var err error
		if history != "" && h > n.Head().H {
			err = stageHistory(n, history, h)
		}
		if err == nil {
			err = n.Import(ctx, b)
		}
		if err != nil {
			var ioErr *os.PathError
			switch {
			case n.Halted():
				return consensus.ErrSafetyHalt
			case errors.As(err, &ioErr), ctx.Err() != nil:
				return err
			default:
				return fmt.Errorf("height %d: %w", h, errors.Join(errCandidate, err))
			}
		}
		head, err := n.Records().InstalledHeadAt(h)
		if err != nil {
			return err
		}
		if err = output.Encode(head); err != nil {
			return err
		}
	}
	return nil
}

func readBatch(path string, domain protocol.BlockIDDomain) (da.BatchManifest, [][]byte, error) {
	m, err := jsonfile.Read[da.BatchManifest](filepath.Join(path, "manifest.json"))
	if err != nil {
		return da.BatchManifest{}, nil, err
	}
	if len(m.BlobVersionedHashes) == 0 || len(m.BlobVersionedHashes) > da.MaxBatchBlobs {
		return da.BatchManifest{}, nil, errors.New("invalid blob count")
	}
	blobs := make([]kzg4844.Blob, len(m.BlobVersionedHashes))
	for i := range blobs {
		path := filepath.Join(path, fmt.Sprintf("%d.blob", i))
		b, err := os.ReadFile(path) // #nosec G304 -- caller-selected retrieval directory.
		if err != nil {
			return da.BatchManifest{}, nil, err
		}
		if len(b) != len(blobs[i]) {
			return da.BatchManifest{}, nil, da.BlobMismatch(i)
		}
		copy(blobs[i][:], b)
	}
	records, err := da.RecoverBatch(m, blobs, domain)
	if err != nil {
		return da.BatchManifest{}, nil, err
	}
	return m, records, nil
}

func settlementRoute(ctx context.Context, route, source string, network common.Hash, a *da.Archive, installed func(uint64) (protocol.Head, error)) (common.Hash, protocol.Head, error) {
	cmd := exec.CommandContext(ctx, "node", "tools/da/derive.mjs", route, source, "--anchor") // #nosec G204 -- fixed program and argv.
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	var facts struct {
		Network, Profile, Instance common.Hash
		Accepted                   struct {
			H                                                    uint64 `json:",string"`
			E                                                    uint64 `json:",string"`
			BlockID, ConsensusRoot, ExecutionHash, ExecutionRoot common.Hash
		}
	}
	var head protocol.Head
	if err != nil && ctx.Err() != nil {
		return common.Hash{}, head, context.Cause(ctx)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 75 {
		return common.Hash{}, head, fmt.Errorf("%w: settlement route", errNotAvailable)
	}
	if err != nil {
		return common.Hash{}, head, err
	}
	if err = json.Unmarshal(data, &facts); err != nil {
		return common.Hash{}, head, err
	}
	if facts.Network != network {
		return common.Hash{}, head, errors.New("unexpected settlement network")
	}
	v := facts.Accepted
	head, err = installed(v.H)
	if err != nil {
		return common.Hash{}, head, err
	}
	if head.H != v.H || head.E != v.E || head.BlockID != v.BlockID || head.ConsensusRoot != v.ConsensusRoot || head.ExecutionHash != v.ExecutionHash || head.ExecutionRoot != v.ExecutionRoot {
		return common.Hash{}, head, errors.New("accepted anchor differs from installed source")
	}
	return facts.Profile, head, a.Bind(network, facts.Instance)
}

func stageHistory(n *metisnode.Node, dir string, h uint64) error {
	src, err := jsonfile.Read[l1source.History](filepath.Join(dir, fmt.Sprintf("%d.history.json", h)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return n.StageHistory(&src)
}

var errInvalidMirrorBlob = errors.New("invalid mirror blob")

func fetchBlob(ctx context.Context, args []string, dst io.Writer) error {
	var expected common.Hash
	if err := expected.UnmarshalText([]byte(args[0])); err != nil {
		return err
	}
	var reasons []error
	for _, url := range args[1:] {
		var blob kzg4844.Blob
		read, cancel := context.WithTimeout(ctx, 30*time.Second)
		data, err := get(read, url, len(blob))
		cancel()
		if err != nil {
			if errors.Is(err, errObjectTooLarge) {
				err = errors.Join(errInvalidMirrorBlob, err)
			}
			reasons = append(reasons, err)
			continue
		}
		if len(data) != len(blob) {
			reasons = append(reasons, fmt.Errorf("%w: incorrect length", errInvalidMirrorBlob))
			continue
		}
		copy(blob[:], data)
		commitment, err := kzg4844.BlobToCommitment(&blob)
		if err != nil || kzg4844.CalcBlobHashV1(sha256.New(), &commitment) != expected {
			reasons = append(reasons, fmt.Errorf("%w: differs from manifest", errInvalidMirrorBlob))
			continue
		}
		_, err = dst.Write(data)
		return err
	}
	return errors.Join(reasons...)
}

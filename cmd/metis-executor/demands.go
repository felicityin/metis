package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/metisl2/metis/executor/indexer"
	"github.com/metisl2/metis/executor/publication"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source/checkpoint"
	"github.com/metisl2/metis/protocol/bridge"
)

type readyEvidence struct {
	AcceptedID, Checkpoint common.Hash
	Height                 uint64 `json:"height,string"`
}

// Consume only pending T21 notifications. A durable cursor per source domain
// visits every still-required closed epoch when an Accepted spans several epochs.
func stageDemands(ctx context.Context, c proofConfig, image *genesis.Image, index *indexer.Index, ledger *pebble.DB) error {
	dir := filepath.Join(c.EvidenceWork, "executor-demands")
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, f.Name())
		d, err := jsonfile.Read[readyEvidence](path)
		if err == nil && f.Name() != d.AcceptedID.Hex()+"."+d.Checkpoint.Hex()+".json" {
			err = errors.New("invalid finality notification identity")
		}
		if err == nil {
			jobCtx, cancel := context.WithTimeout(ctx, c.workTimeout)
			err = stageDemand(jobCtx, c, image, index, ledger, d)
			cancel()
		}
		if err == nil {
			err = os.Remove(path)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("T21 %s: %w", f.Name(), err))
		}
	}
	return errors.Join(failures...)
}
func stageDemand(ctx context.Context, c proofConfig, image *genesis.Image, index *indexer.Index, ledger *pebble.DB, d readyEvidence) error {
	s, err := demandSnapshot(ctx, c, image, index, d)
	if err != nil {
		return err
	}
	active, _, ok := image.OutboxProfile(s.Head.E)
	if !ok || !s.Checkpoint.Present {
		return nil
	}
	domains := []bridge.SourceDomain{active}
	initial, _, ok := image.OutboxProfile(0)
	if ok && initial.OutboxInstanceId != active.OutboxInstanceId {
		domains = append(domains, initial)
	}
	stage := filepath.Join(c.EvidenceWork, "executor-objects")
	if err = os.MkdirAll(stage, 0700); err != nil {
		return err
	}
	for _, domain := range domains {
		if err := stageEpochs(ctx, c, index, ledger, d, domain, domain.OutboxInstanceId == active.OutboxInstanceId, stage); err != nil {
			return err
		}
	}
	return nil
}

func epochCursor(ledger *pebble.DB, key []byte) (uint64, error) {
	next := uint64(0)
	b, close, err := ledger.Get(key)
	if err == nil {
		if len(b) != 8 {
			_ = close.Close()
			return 0, errors.New("invalid staged Epoch cursor")
		}
		next = binary.BigEndian.Uint64(b)
		_ = close.Close()
	} else if !errors.Is(err, pebble.ErrNotFound) {
		return 0, err
	}
	return next, nil
}

func stageEpochs(ctx context.Context, c proofConfig, index *indexer.Index, ledger *pebble.DB, d readyEvidence, domain bridge.SourceDomain, active bool, stage string) error {
	id, err := domain.Hash()
	if err != nil {
		return err
	}
	key := publication.StagedEpochsKey(id)
	next, err := epochCursor(ledger, key)
	if err != nil {
		return err
	}
	for epoch := next; ; epoch++ {
		r, _, err := index.EpochAt(id, epoch, d.Height)
		if errors.Is(err, pebble.ErrNotFound) {
			break
		}
		if err != nil {
			return err
		}
		manifest := filepath.Join(stage, fmt.Sprintf("%s.%s.%s.%d.json", d.AcceptedID, d.Checkpoint, id, epoch))
		cmd := exec.CommandContext(ctx, "node", "tools/bridge/stage-root.mjs", c.EvidenceWork, d.AcceptedID.Hex(), d.Checkpoint.Hex(), stage, manifest, domain.OutboxInstanceId.Hex(), strconv.FormatUint(epoch, 10), c.RPC, c.ArchiveRPC) // #nosec G204 G702 -- fixed local script, direct argv, typed protocol IDs and operator paths/URLs.
		cmd.Env = append(os.Environ(), "METIS_EXECUTOR_INBOX="+c.Inbox)
		cmd.Stderr = os.Stderr
		if err = cmd.Run(); err != nil {
			return err
		}
		if r.EpochCount < r.EpochCapacity && active {
			break
		}
		// The staging producer synchronously committed the exact task to the inbox.
		if err = ledger.Set(key, binary.BigEndian.AppendUint64(nil, epoch+1), pebble.Sync); err != nil {
			return err
		}
	}
	return nil
}

func demandSnapshot(ctx context.Context, c proofConfig, image *genesis.Image, index *indexer.Index, d readyEvidence) (indexer.Snapshot, error) {
	accepted, err := verifyDemandPostAnchor(c.EvidenceWork, image, d)
	if err != nil {
		return indexer.Snapshot{}, err
	}
	if err = verifyRegisteredID(ctx, io.Discard, c.EvidenceWork, d.Checkpoint, image.SourceAuthority(), 2*time.Minute); err != nil {
		return indexer.Snapshot{}, err
	}
	s, err := index.At(d.Height)
	if err == nil {
		return s, s.MatchAccepted(accepted)
	}
	if !errors.Is(err, pebble.ErrNotFound) {
		return s, err
	}
	if c.ArchiveRPC == "" {
		return s, errors.New("missing Archive for Accepted above indexed history")
	}
	archive, err := rpc.DialContext(ctx, c.ArchiveRPC)
	if err != nil {
		return s, err
	}
	defer archive.Close()
	return index.SyncAccepted(ctx, image, archive, accepted)
}

func verifyDemandPostAnchor(work string, image *genesis.Image, d readyEvidence) (checkpoint.VerifiedAccepted, error) {
	var empty checkpoint.VerifiedAccepted
	route, ok := image.AcceptedRoute()
	if !ok {
		return empty, errors.New("no approved Genesis settlement route")
	}
	dir := filepath.Join(work, "accepted-finality")
	reg, err := jsonfile.Read[checkpoint.Registration](filepath.Join(dir, d.Checkpoint.Hex()+".registration.json"))
	if err != nil {
		return empty, err
	}
	auth := image.SourceAuthority()
	anchor, err := reg.Anchor(d.Checkpoint, auth.GloasEpoch, auth.Preset)
	if err != nil {
		return empty, err
	}
	proof, err := jsonfile.Read[checkpoint.AcceptedEvidence](filepath.Join(dir, d.AcceptedID.Hex()+"."+d.Checkpoint.Hex()+".evidence.json"))
	if err != nil {
		return empty, err
	}
	if proof.Height != d.Height {
		return empty, errors.New("notification height differs from Accepted evidence")
	}
	return anchor.VerifyAccepted(route, d.AcceptedID, proof)
}

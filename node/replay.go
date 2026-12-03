package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/ethereum/go-ethereum/common"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/internal/telemetry"
	"github.com/metisl2/metis/l1source"
	"github.com/metisl2/metis/protocol"
	rolesigner "github.com/metisl2/metis/signer"
	"github.com/metisl2/metis/storage"
)

// ReplayBundle checks already installed records for signed conflicts and
// independently verifies the witness before installing a consecutive successor.
func (n *Node) ReplayBundle(ctx context.Context, b storage.ReplayBundle, signer *rolesigner.Signer, observed *protocol.PublicAuction) (protocol.SignedHeader, error) {
	if n.halted {
		return protocol.SignedHeader{}, consensus.ErrSafetyHalt
	}
	r, err := protocol.DecodeRecord(b.Record)
	if err != nil {
		return protocol.SignedHeader{}, err
	}
	signed := protocol.SignedHeader{Header: r.Header, Signature: r.Signature}
	if r.Header.Height <= n.head.H {
		return signed, n.importRecord(ctx, b.Record, r, nil)
	}
	if r.Header.Height != n.head.H+1 {
		return signed, errors.New("nonconsecutive history")
	}
	return signed, n.replayNext(ctx, b, r, signer, observed)
}

func (n *Node) replayNext(ctx context.Context, b storage.ReplayBundle, r *protocol.Record, signer *rolesigner.Signer, observed *protocol.PublicAuction) error {
	verifyCtx, end := telemetry.Start(ctx, "sync", "replay_verify")
	expected, err := n.verifyReplayBundle(verifyCtx, b, r, signer, observed)
	end(telemetry.Result(err))
	if err != nil {
		return err
	}
	return n.importRecord(ctx, b.Record, r, &expected)
}

func (n *Node) verifyReplayBundle(ctx context.Context, b storage.ReplayBundle, r *protocol.Record, signer *rolesigner.Signer, observed *protocol.PublicAuction) (protocol.Head, error) {
	if len(b.Source) > 0 {
		var h l1source.History
		if err := json.Unmarshal(b.Source, &h); err != nil {
			return protocol.Head{}, err
		}
		if err := n.StageHistory(&h); err != nil {
			return protocol.Head{}, err
		}
	}
	return n.verifyAuctionWitness(ctx, r, b.Witness, signer, observed)
}

// ReplayDirectory resumes at the installed head and binds each file to its height.
func (n *Node) ReplayDirectory(ctx context.Context, dir string, count uint64, signer *rolesigner.Signer) error {
	disk, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = disk.Close() }()
	return n.ReplayArchive(ctx, count, signer, func(h uint64) (storage.ReplayBundle, error) {
		return storage.ReadReplayBundle(disk, h)
	}, nil)
}

// ReplayArchive verifies each numbered successor from a single source. During
// prune verification, installedID authenticates its signed header against the
// original node and returns the committed ID before the witness is consumed.
func (n *Node) ReplayArchive(ctx context.Context, through uint64, signer *rolesigner.Signer, load func(uint64) (storage.ReplayBundle, error), installedID func(protocol.SignedHeader) (common.Hash, error)) error {
	for n.head.H < through {
		if n.halted {
			return consensus.ErrSafetyHalt
		}
		h := n.head.H + 1
		b, err := load(h)
		if err != nil {
			return err
		}
		r, err := protocol.DecodeRecord(b.Record)
		if err != nil {
			return fmt.Errorf("record at %d: %w", h, err)
		}
		if r.Header.Height != h {
			return fmt.Errorf("archive returned height %d for %d", r.Header.Height, h)
		}
		var want common.Hash
		if installedID != nil {
			want, err = installedID(protocol.SignedHeader{Header: r.Header, Signature: r.Signature})
			if err != nil {
				return err
			}
		}
		if err = n.replayNext(ctx, b, r, signer, nil); err != nil {
			return fmt.Errorf("replay height %d: %w", h, err)
		}
		if installedID != nil && n.head.BlockID != want {
			return fmt.Errorf("archive differs at height %d", h)
		}
	}
	return nil
}

func (n *Node) ExportBundle(h uint64) (storage.ReplayBundle, error) {
	record, witness, err := n.Export(h)
	if err != nil {
		return storage.ReplayBundle{}, err
	}
	source, err := storage.ReadArchiveSource(n.cl, h)
	return storage.ReplayBundle{Record: record, Witness: witness, Source: source}, err
}

// ExportReplayPart reads only the base record/source or one bounded Witness segment.
// part zero selects the base; segments are numbered from one on the wire.
func (n *Node) ExportReplayPart(h, part uint64) (storage.ReplayBundle, storage.WitnessIndex, error) {
	var b storage.ReplayBundle
	var index storage.WitnessIndex
	if h == 0 || h > n.head.H {
		return b, index, errors.New("height outside installed history")
	}
	index, err := storage.ReadWitnessIndex(n.cl, h)
	if err != nil {
		return b, index, err
	}
	if part != 0 {
		size, err := index.SizeAt(part - 1)
		if err != nil {
			return b, index, err
		}
		b.Witness, err = storage.ReadWitnessPart(n.cl, h, part-1)
		if err == nil && uint64(len(b.Witness)) != size {
			err = errors.New("incomplete stored witness")
		}
		return b, index, err
	}
	if index.Length == 0 {
		b, err = n.ExportBundle(h)
		if err != nil || len(b.Witness) <= storage.WitnessSegmentBytes {
			return b, index, err
		}
		// An installed archive can predate segmented storage. Index its immutable
		// existing bytes once so subsequent chunk requests read only one row.
		rows := n.cl.NewBatch()
		if err = storage.PutWitness(rows, h, b.Witness); err != nil {
			return b, index, err
		}
		if err = rows.Write(); err != nil {
			return b, index, err
		}
		index, err = storage.ReadWitnessIndex(n.cl, h)
		b.Witness = nil
		return b, index, err
	}
	b.Record, err = n.cl.Get(storage.RecordKey(h))
	if err == nil {
		b.Source, err = storage.ReadArchiveSource(n.cl, h)
	}
	return b, index, err
}

// Archive includes the execution material used by independent clients.
type Archive struct {
	storage.ReplayBundle
	Header, BAL    []byte
	Head           protocol.Head
	GenesisBlockID common.Hash
}

func (n *Node) ExportArchive(h uint64) (Archive, error) {
	b, err := n.ExportBundle(h)
	if err != nil {
		return Archive{}, err
	}
	r, err := protocol.DecodeRecord(b.Record)
	if err != nil {
		return Archive{}, err
	}
	head, err := n.Records().HeadAt(r.Header)
	if err != nil {
		return Archive{}, err
	}
	a := Archive{ReplayBundle: b, Head: head, GenesisBlockID: n.image.Commitments.GenesisBlockID}
	if protocol.CommitResult(r.Header.Kind) == protocol.Normal {
		a.Header, a.BAL, err = storage.NewExecution(n.el, n.cl).ReplayMaterial(head.ExecutionHash, head.E, n.head.E)
	}
	return a, err
}

package chainview

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/execution"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/storage"
)

// Requests outside installed replay inputs.
var (
	ErrNoReplayInput   = errors.New("genesis has no replay input")
	ErrUnpublished     = errors.New("unpublished height")
	ErrWitnessPartSpan = errors.New("witness part outside witness")
)

// ReplayWitness locates the archived replay Witness of one height without loading it.
type ReplayWitness struct {
	Length uint64
	Hash   common.Hash // Keccak256 of the complete Witness bytes.
}

// ReplayInput is the retained material an independent replay of one height
// consumes, plus the L1 source state a resumed replay needs after that height.
type ReplayInput struct {
	Head    protocol.Head
	Record  []byte
	Witness ReplayWitness
	// Header is the execution header RLP of a NORMAL, else nil.
	Header []byte
	// History is the l1source.History JSON archived with this record, if any.
	History []byte
	// Published is the source publication installed at this height and
	// AnchorInput its SSZ preimage.
	Published   *protocol.SourcePublication
	AnchorInput []byte
	// PendingHistory authenticates the successor planned by this record but
	// not yet published by a NORMAL, else nil.
	PendingHistory []byte
}

// ReplayInput reads only installed rows; it never re-indexes or re-executes.
func (n *View) ReplayInput(ctx context.Context, height uint64) (*ReplayInput, error) {
	if err := n.checkReplayHeight(height); err != nil {
		return nil, err
	}
	raw, err := n.InstalledRecord(height)
	if err != nil {
		return nil, err
	}
	r, err := protocol.DecodeRecord(raw)
	if err != nil {
		return nil, err
	}
	head, err := n.InstalledHeadAt(height)
	if err != nil {
		return nil, err
	}
	witness, err := n.replayWitness(ctx, height)
	if err != nil {
		return nil, err
	}
	in := &ReplayInput{Head: head, Record: raw, Witness: witness}
	if protocol.CommitResult(r.Header.Kind) == protocol.Normal {
		in.Header = rawdb.ReadHeaderRLP(n.el, head.ExecutionHash, head.E)
		if len(in.Header) == 0 {
			return nil, errors.New("missing installed execution header")
		}
	}
	if in.History, err = storage.ReadArchiveSource(n.cl, height); err != nil {
		return nil, err
	}
	if in.Published, in.AnchorInput, err = n.installedSource(height); err != nil {
		return nil, err
	}
	// A record only plans a source other than the installed one when it was
	// archived with that source's History, which a NORMAL has not yet consumed.
	if r.Open.PublicationPlan != in.Published.AnchorRoot {
		if in.History == nil {
			return nil, errors.New("missing pending source history")
		}
		in.PendingHistory = in.History
	}
	return in, nil
}

// ReplayWitnessPart returns Witness bytes [offset, offset+size) of an installed height.
// The range must lie within one stored segment.
func (n *View) ReplayWitnessPart(ctx context.Context, height, offset, size uint64) ([]byte, error) {
	if err := n.checkReplayHeight(height); err != nil {
		return nil, err
	}
	index, single, err := n.witnessRows(ctx, height)
	if err != nil {
		return nil, err
	}
	segment, start, row := uint64(0), offset, single
	if index.Length != 0 {
		if offset >= index.Length {
			return nil, ErrWitnessPartSpan
		}
		segment, start = offset/storage.WitnessSegmentBytes, offset%storage.WitnessSegmentBytes
		if row, err = storage.ReadWitnessPart(n.cl, height, segment); err != nil {
			return nil, err
		}
		if want, err := index.SizeAt(segment); err != nil || uint64(len(row)) != want {
			return nil, errors.New("incomplete stored witness")
		}
	}
	if start >= uint64(len(row)) || size == 0 {
		return nil, ErrWitnessPartSpan
	}
	return row[start:min(start+size, uint64(len(row)))], nil
}

func (n *View) checkReplayHeight(height uint64) error {
	if height == 0 {
		return ErrNoReplayInput
	}
	if height > n.head.H {
		return ErrUnpublished
	}
	if first := n.FirstRecord(); first == 0 || height < first {
		return execution.HistoryUnavailable("replay input", "H", n.historyBase.H+1)
	}
	return nil
}

// replayWitness reads the segment index or, for a single row, hashes it.
func (n *View) replayWitness(ctx context.Context, height uint64) (ReplayWitness, error) {
	index, single, err := n.witnessRows(ctx, height)
	if err != nil || index.Length != 0 {
		return ReplayWitness{index.Length, index.Hash}, err
	}
	return ReplayWitness{uint64(len(single)), crypto.Keccak256Hash(single)}, nil
}

// witnessRows returns the segment index of a segmented Witness, else its single row.
func (n *View) witnessRows(ctx context.Context, height uint64) (storage.WitnessIndex, []byte, error) {
	if err := context.Cause(ctx); err != nil {
		return storage.WitnessIndex{}, nil, err
	}
	index, err := storage.ReadWitnessIndex(n.cl, height)
	if err != nil || index.Length != 0 {
		return index, nil, err
	}
	available, err := n.cl.Has(storage.WitnessKey(height))
	if err != nil {
		return index, nil, err
	}
	if !available {
		through, err := n.backend.WitnessPrunedThrough()
		if err == nil && height <= through {
			return index, nil, execution.HistoryUnavailable("execution witness", "H", through+1)
		}
		return index, nil, execution.MissingHistory{Kind: "execution witness", Unit: "H", Height: height}
	}
	raw, err := storage.ReadWitnessPart(n.cl, height, 0)
	if err == nil && len(raw) == 0 {
		err = errors.New("empty stored witness")
	}
	return index, raw, err
}

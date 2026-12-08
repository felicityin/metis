package node

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/stateless"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/rlp"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/execution"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/l1source"
	"github.com/metisl2/metis/protocol"
	rolesigner "github.com/metisl2/metis/signer"
	"github.com/metisl2/metis/state"
	"github.com/metisl2/metis/storage"
)

func (n *Node) encodeWitness(el *stateless.Witness, next *state.BidState) ([]byte, error) {
	rows, err := consensus.NativeValues(*n.native)
	if err != nil {
		return nil, err
	}
	proof, err := n.native.SnapshotProof(next)
	if err != nil {
		return nil, err
	}
	return rlp.EncodeToBytes(&consensus.Witness{Parent: n.head, NativeValues: rows, Proof: proof, EL: el})
}

// VerifyWitness replays a signed record from the caller's trusted common head,
// the approved Genesis, separately authenticated source, exported native values and EL read set.
func (n *Node) VerifyWitness(ctx context.Context, record, encoded []byte) (protocol.Head, error) {
	return n.VerifyAuctionWitness(ctx, record, encoded, nil, nil)
}

// VerifyAuctionWitness authenticates the final record before comparing it to
// active validator signatures collected by this node and its winner signer.
func (n *Node) VerifyAuctionWitness(ctx context.Context, record, encoded []byte, signer *rolesigner.Signer, observed *protocol.PublicAuction) (protocol.Head, error) {
	r, err := protocol.DecodeRecord(record)
	if err != nil {
		return protocol.Head{}, err
	}
	return n.verifyAuctionWitness(ctx, r, encoded, signer, observed)
}

func (n *Node) verifyAuctionWitness(ctx context.Context, r *protocol.Record, encoded []byte, signer *rolesigner.Signer, observed *protocol.PublicAuction) (protocol.Head, error) {
	// Resolve independently authenticated source material outside the isolated
	// witness database, then verify signing obligations in the live node.
	anchor, err := n.planned(r.Open.PublicationPlan)
	if err != nil {
		return protocol.Head{}, err
	}
	next, err := n.replayWitness(ctx, r, encoded, n.head, n.source, n.frozen, anchor)
	if err != nil {
		return protocol.Head{}, err
	}
	if observed != nil {
		if err := n.VerifyPublicAuction(observed); err != nil {
			return protocol.Head{}, err
		}
	}
	if err := n.auction().CheckAuctionResult(r, signer, observed); err != nil {
		return protocol.Head{}, err
	}
	return next.Head, nil
}

func (n *History) replayWitness(ctx context.Context, r *protocol.Record, encoded []byte, parent protocol.Head, source sourceState, frozen execution.NormalContext, anchor l1source.Anchor) (consensus.WitnessResult, error) {
	// Both callers have authenticated the publication plan of this exact record.
	round := consensus.Round{Head: parent, Image: n.image, Frozen: frozen,
		Published: source.parent, ParentPublication: source.parentRoot, AppliedPublication: source.applied,
		Planned: func(common.Hash) (l1source.Anchor, error) { return anchor, nil },
	}
	return round.VerifyWitness(ctx, r, encoded, func(disk ethdb.Database) core.ChainContext {
		return &History{head: parent, installedBackend: &installedBackend{image: n.image, config: n.config, el: disk}}
	})
}

// ArchiveCursor retains the authenticated inputs needed by the next stateless
// replay. It is advanced only after validating the original signed record.
type ArchiveCursor struct {
	Head              protocol.Head
	Published         l1source.Anchor
	Applied           common.Hash
	OriginStorageRoot common.Hash
}

func (n *History) GenesisArchiveCursor() ArchiveCursor {
	return ArchiveCursor{n.Records().GenesisHead(), n.image.Anchor(), n.profile.AnchorRoot, n.image.FrozenExecution().OriginStorageRoot}
}

// ArchiveCursorAt reopens a trusted installed parent for checking a bundle
// that an Archive already passed during its incremental replay.
func (n *History) ArchiveCursorAt(ctx context.Context, height uint64) (ArchiveCursor, error) {
	if height == 0 {
		return n.GenesisArchiveCursor(), nil
	}
	replay, err := n.replayedNode(ctx, height)
	if err != nil {
		return ArchiveCursor{}, err
	}
	return ArchiveCursor{replay.head, replay.source.parent, replay.source.applied, replay.frozen.OriginStorageRoot}, nil
}

func (n *History) AdvanceArchiveCursor(ctx context.Context, cur ArchiveCursor, r *protocol.Record, b storage.ReplayBundle) (ArchiveCursor, error) {
	parentRoot, err := n.image.AnchorRoot(cur.Published)
	if err != nil {
		return cur, err
	}
	anchor := cur.Published
	if r.Open.PublicationPlan != parentRoot {
		var history l1source.History
		if err := json.Unmarshal(b.Source, &history); err != nil {
			return cur, err
		}
		anchor, err = history.Successor(n.image.SourceAuthority(), cur.Published)
		if err != nil {
			return cur, err
		}
		root, err := n.image.AnchorRoot(anchor)
		if err != nil || root != r.Open.PublicationPlan {
			return cur, errors.New("archive source differs from signed publication plan")
		}
	} else if len(b.Source) != 0 {
		return cur, errors.New("unexpected archive source for inherited publication plan")
	}
	frozen := n.image.FrozenExecution()
	frozen.OriginStorageRoot = cur.OriginStorageRoot
	next, err := n.replayWitness(ctx, r, b.Witness, cur.Head, sourceState{cur.Published, parentRoot, cur.Applied}, frozen, anchor)
	if err != nil {
		return cur, err
	}
	if next.Head.E != cur.Head.E {
		cur.Published, cur.Applied, cur.OriginStorageRoot = anchor, parentRoot, next.OriginStorageRoot
	}
	cur.Head = next.Head
	return cur, nil
}

// storeNative writes the successor's recoverable typed preimages under its immutable root.
type nativeSnapshot struct {
	Values [][]byte
	Proof  state.Frontier
}

func (n *Node) storeNative(s state.BidState) error {
	values, err := consensus.NativeValues(s)
	if err != nil {
		return err
	}
	// The published source leaf is opened too, for ReplayResume at this height.
	proof, err := s.SnapshotProof(nil, state.TypedKey{Namespace: genesis.SourceAnchorNamespace})
	if err != nil {
		return err
	}
	data, err := rlp.EncodeToBytes(nativeSnapshot{values, proof})
	if err != nil {
		return err
	}
	root := s.Tree.Root()
	return n.stateDB.Put(storage.NativeSnapshotKey(common.Hash(root)), data)
}

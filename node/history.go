package node

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/protocol"
	rolesigner "github.com/metisl2/metis/signer"
	"github.com/metisl2/metis/storage"
)

// A node may have imported history while its signer was offline. Before opening
// the next auction, reconcile newly installed heights with this signer's journal.
func (n *Node) checkSigningHistory(s *rolesigner.Signer) error {
	if n.base != nil {
		return errors.New("snapshot Full node cannot resume signing")
	}
	return s.CheckHistory(n.head, func(h uint64) (common.Hash, error) {
		raw, err := n.cl.Get(storage.CommitKey(h))
		return common.BytesToHash(raw), err
	}, n.Records().InstalledRecord)
}

// The installed or pending record has already passed full verification. A
// second authenticated header establishes equivocation independently of the
// attached body's validity. A changed encoding alone does not establish it.
func (n *Node) checkConflict(known, incoming []byte, r *protocol.Record) error {
	prior, err := protocol.DecodeRecord(known)
	if err != nil {
		return err
	}
	installed := protocol.SignedHeader{Header: prior.Header, Signature: prior.Signature}
	candidate := protocol.SignedHeader{Header: r.Header, Signature: r.Signature}
	conflict, err := consensus.HeaderConflict(installed, candidate)
	if err != nil {
		return err
	}
	if !conflict {
		return errors.New("record differs from installed or pending history")
	}
	return n.haltOnConflict(incoming)
}

func (n *Node) haltOnConflict(incoming []byte) error {
	n.markHalted()
	return errors.Join(consensus.ErrSafetyHalt, storage.StoreConflictEvidence(n.cl, incoming))
}

// Mark the published snapshot without exposing any in-progress working state.
func (n *Node) markHalted() {
	n.halted = true
	if n.runtime != nil {
		if previous := n.runtime.published.Load(); previous != nil {
			view := *previous
			view.halted = true
			n.runtime.published.Store(&view)
		}
	}
}

// CheckInstalledHeader persists authenticated evidence of a second signed result.
func (n *Node) CheckInstalledHeader(h protocol.SignedHeader) error {
	if n.halted {
		return consensus.ErrSafetyHalt
	}
	prior, err := n.Records().SignedHeaderAt(h.Header.Height)
	if err != nil {
		return err
	}
	if h == prior {
		return nil
	}
	conflict, err := consensus.HeaderConflict(prior, h)
	if err != nil {
		return err
	}
	if !conflict {
		return fmt.Errorf("%w: header differs from installed signed result", consensus.ErrInvalidSignedHeader)
	}
	raw, err := protocol.MarshalSSZ(&h)
	if err != nil {
		return err
	}
	return n.haltOnConflict(raw)
}

// ObserveNextHeader retains the first authenticated result until its height is
// installed. Two signed results establish equivocation even if neither body is available.
func (n *Node) ObserveNextHeader(h protocol.SignedHeader) error {
	if n.halted {
		return consensus.ErrSafetyHalt
	}
	if err := n.round().VerifyNextHeader(h); err != nil {
		return err
	}
	if n.observed != nil && n.observed.Header == h.Header {
		return nil
	}
	raw, err := protocol.MarshalSSZ(&h)
	if err != nil {
		return err
	}
	if n.observed != nil {
		return n.haltOnConflict(raw)
	}
	if err := storage.StoreObservedHeader(n.cl, raw); err != nil {
		return err
	}
	n.observed = &h
	return nil
}

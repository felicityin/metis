package node

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/protocol"
)

type settlementBackend struct {
	dir        string
	onConflict func([]byte) error
}

func (n *History) SettlementView() (protocol.SettlementView, error) {
	var empty protocol.SettlementView
	if n.settlement.dir == "" {
		return empty, nil
	}
	view, err := jsonfile.Read[protocol.SettlementView](filepath.Join(n.settlement.dir, "settlement-heads.json"))
	if errors.Is(err, os.ErrNotExist) {
		return n.snapshotView(), nil
	}
	if err != nil {
		return empty, err
	}
	if view.Network != n.profile.Instance || view.Genesis != n.image.Commitments.GenesisBlockID || view.Instance == (common.Hash{}) || view.CanonicalView == (common.Hash{}) || view.SafeView == (common.Hash{}) {
		return empty, errors.New("wrong settlement view identity")
	}
	if (view.Finalized != nil) != (view.FinalizedID != (common.Hash{})) || (view.Accepted != nil) != (view.AcceptedID != (common.Hash{})) {
		return empty, errors.New("missing accepted identity")
	}
	if err := n.checkSnapshotFinalized(view); err != nil {
		return empty, err
	}
	if err := n.checkFinalizedRecords(view); err != nil {
		return empty, err
	}
	selectInstalled(&view, n.head.H)
	n.includeSnapshotFinality(&view)
	observed := []*protocol.Head{view.StrictDASafe, view.Accepted, view.Finalized}
	for _, h := range observed {
		if h == nil || !n.hasConsensusHeight(h.H) {
			continue
		}
		if err = n.matchSettlementHead(h, view); err != nil {
			return empty, err
		}
	}
	return view, nil
}

func (n *History) checkFinalizedRecords(view protocol.SettlementView) error {
	var foundTip bool
	for _, record := range view.FinalizedRecords {
		if !n.hasConsensusHeight(record.Head.H) {
			continue
		}
		if err := n.matchSettlementHead(&record.Head, view); err != nil {
			return err
		}
		if err := n.matchFinalizedOutbox(record, view); err != nil {
			return err
		}
		if view.Finalized != nil && record.Head.H == view.Finalized.H && record.ID == view.FinalizedID {
			foundTip = true
		}
	}
	if n.outbox.OutboxDomain != (common.Hash{}) && view.Finalized != nil && n.hasConsensusHeight(view.Finalized.H) && !foundTip {
		return errors.New("missing finalized Outbox record")
	}
	return nil
}

func (n *History) matchFinalizedOutbox(record protocol.FinalizedRange, view protocol.SettlementView) error {
	if record.Outbox == nil {
		if n.outbox.OutboxDomain != (common.Hash{}) {
			return errors.New("missing finalized Outbox checkpoint")
		}
	} else {
		local, err := n.InstalledOutbox(record.Head)
		if err != nil {
			return err
		}
		if local != *record.Outbox {
			return n.haltOnSettlementConflict(view)
		}
	}
	return nil
}

// Check concrete finalized identities before selecting the locally installed prefix.
func (n *History) checkSnapshotFinalized(view protocol.SettlementView) error {
	if n.base != nil && view.Instance != n.base.Trust.Route.Instance {
		return errors.New("wrong settlement instance for snapshot")
	}
	check := func(h uint64, id common.Hash) error {
		if (n.base != nil && h == n.base.Head.H && id != n.base.Trust.AcceptedID) ||
			(n.historyBase != nil && h == n.historyBase.Head.H && id != n.historyBase.Trust.AcceptedID) {
			return n.haltOnSettlementConflict(view)
		}
		key := stateAcceptedIDKey(h)
		exists, err := n.cl.Has(key)
		if err != nil || !exists {
			return err
		}
		original, err := n.cl.Get(key)
		if err != nil {
			return err
		}
		if common.BytesToHash(original) != id {
			return n.haltOnSettlementConflict(view)
		}
		return nil
	}
	if view.Finalized != nil {
		if err := check(view.Finalized.H, view.FinalizedID); err != nil {
			return err
		}
	}
	for _, r := range view.FinalizedRecords {
		if err := check(r.Head.H, r.ID); err != nil {
			return err
		}
	}
	return nil
}

func (n *History) matchSettlementHead(h *protocol.Head, view protocol.SettlementView) error {
	installed, err := n.Records().InstalledHeadAt(h.H)
	if err != nil {
		return err
	}
	if installed.BlockID != h.BlockID || installed.ConsensusRoot != h.ConsensusRoot || installed.E != h.E || installed.ExecutionHash != h.ExecutionHash || installed.ExecutionRoot != h.ExecutionRoot {
		return n.haltOnSettlementConflict(view)
	}
	h.Time = installed.Time
	return nil
}

func (n *History) haltOnSettlementConflict(view protocol.SettlementView) error {
	raw, err := json.Marshal(view)
	if err != nil {
		return err
	}
	return n.settlement.onConflict(raw)
}

// A conflict at a published height remains a conflict as the installed history
// extends. Serialize the halt with live installation and signing.
func (n *Node) persistSettlementConflict(raw []byte) error {
	n.Coordinator().Lock()
	defer n.Coordinator().Unlock()
	return n.haltOnConflict(raw)
}

func (n *History) hasConsensusHeight(h uint64) bool {
	return h <= n.head.H && (n.historyBase == nil || h >= n.historyBase.Head.H)
}
func (n *History) snapshotView() protocol.SettlementView {
	if n.base != nil {
		h := n.base.Head
		t := n.base.Trust
		return protocol.SettlementView{Network: t.Route.Network, Instance: t.Route.Instance, Genesis: n.image.Commitments.GenesisBlockID, Accepted: &h, Finalized: &h, AcceptedID: t.AcceptedID, FinalizedID: t.AcceptedID}
	}
	return protocol.SettlementView{}
}
func (n *History) includeSnapshotFinality(view *protocol.SettlementView) {
	b := n.base
	if b == nil {
		return
	}
	if view.StrictDASafe != nil && view.StrictDASafe.H < b.Head.H {
		view.StrictDASafe = nil
	}
	if view.Finalized == nil || view.Finalized.H < b.Head.H {
		h := b.Head
		view.Finalized = &h
		view.FinalizedID = b.Trust.AcceptedID
	}
	if view.Accepted == nil || view.Accepted.H < b.Head.H {
		h := b.Head
		view.Accepted = &h
		view.AcceptedID = b.Trust.AcceptedID
	}
}
func selectInstalled(view *protocol.SettlementView, height uint64) {
	// Retain the L1 observation above the local head, and select only an
	// authenticated ancestor that can be matched against an installed commit.
	if view.StrictDASafe != nil && view.StrictDASafe.H > height {
		view.StrictDASafe = nil
		for i := range view.DAPrefix {
			h := &view.DAPrefix[i]
			if h.H <= height && (view.StrictDASafe == nil || h.H > view.StrictDASafe.H) {
				view.StrictDASafe = h
			}
		}
	}
	if view.Finalized != nil && view.Finalized.H > height {
		view.Finalized = nil
		view.FinalizedID = common.Hash{}
		for i := range view.FinalizedRecords {
			r := &view.FinalizedRecords[i]
			if r.ID != (common.Hash{}) && r.Head.H <= height && (view.Finalized == nil || r.Head.H > view.Finalized.H) {
				h := r.Head
				view.Finalized = &h
				view.FinalizedID = r.ID
			}
		}
	}
	view.FinalizedRecords = slices.DeleteFunc(view.FinalizedRecords, func(r protocol.FinalizedRange) bool { return r.Head.H > height })
	view.DAPrefix = nil
}

// InstalledOutbox authenticates the checkpoint request against its installed execution header.
func (n *History) InstalledOutbox(h protocol.Head) (protocol.OutboxCheckpoint, error) {
	var c protocol.OutboxCheckpoint
	domain := n.outbox.OutboxDomainAt(h.E)
	if domain == (common.Hash{}) || h.E == n.image.Execution.Number {
		return c, nil
	}
	requests, err := n.readView().ExecutionRequests(h.ExecutionHash)
	if err != nil {
		return c, err
	}
	header := n.GetHeader(h.ExecutionHash, h.E)
	if header == nil || header.RequestsHash == nil || types.CalcRequestsHash(requests) != *header.RequestsHash {
		return c, errors.New("execution request opening mismatch")
	}
	return protocol.OutboxFromRequests(requests, domain)
}

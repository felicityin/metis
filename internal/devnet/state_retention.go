package devnet

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source/checkpoint"
	metisnode "github.com/metisl2/metis/node"
	"github.com/metisl2/metis/protocol"
	chainsnapshot "github.com/metisl2/metis/snapshot"
)

func (s *service) maintainState(ctx context.Context) error {
	if s.retention.CLState == 0 {
		return nil
	}
	if len(s.archives) != 2 {
		return errPruneArchives
	}
	if s.retention.FinalityEvidence == "" {
		return errors.New("waiting for configured checkpoint evidence and settlement route")
	}
	view := s.node.History()
	head := view.Head()
	if head.H < s.retention.CLState || head.E < s.retention.State {
		return nil
	}
	if !s.pruning.CompareAndSwap(false, true) {
		return errPruneBusy
	}
	defer s.pruning.Store(false)
	settlement, err := view.SettlementView()
	if err != nil {
		return err
	}
	if settlement.StrictDASafe == nil {
		return errors.New("waiting for verified DA coverage")
	}
	progress, err := view.WitnessPruneProgress()
	if err != nil {
		return err
	}
	// Pick the latest installed concrete record satisfying both windows,
	// the DA handoff and the minimum spacing between state rebuilds.
	hLimit := min(head.H-s.retention.CLState, settlement.StrictDASafe.H, progress.Through)
	eLimit := head.E - s.retention.State
	return s.rotateFinalizedState(ctx, view, progress, settlement.FinalizedRecords, hLimit, eLimit)
}

func (s *service) rotateFinalizedState(ctx context.Context, view *metisnode.History, progress metisnode.WitnessPruneProgress, records []protocol.FinalizedRange, hLimit, eLimit uint64) error {
	base := view.StateAnchor()
	minStep := max(uint64(1), s.retention.CLState/2)
	candidates := slices.Clone(records)
	slices.SortFunc(candidates, func(a, b protocol.FinalizedRange) int {
		return cmp.Compare(b.Head.H, a.Head.H)
	})
	var blocked error
	for _, item := range candidates {
		h := item.Head
		if h.H > hLimit || h.E > eLimit || h.H <= base.H || h.H-base.H < minStep {
			continue
		}
		if item.RegisteredID == (common.Hash{}) {
			blocked = errors.New("waiting for independently verified registry checkpoint ID")
			continue
		}
		route, err := jsonfile.Read[checkpoint.AcceptedRoute](s.retention.SettlementRoute)
		if err != nil {
			return err
		}
		reg, err := jsonfile.Read[checkpoint.Registration](filepath.Join(s.retention.FinalityEvidence, item.RegisteredID.Hex()+".registration.json"))
		if err != nil {
			blocked = err
			continue
		}
		evidence, err := jsonfile.Read[checkpoint.AcceptedEvidence](filepath.Join(s.retention.FinalityEvidence, item.ID.Hex()+"."+item.RegisteredID.Hex()+".evidence.json"))
		if err != nil {
			blocked = err
			continue
		}
		trust := chainsnapshot.Trust{Route: route, RegisteredID: item.RegisteredID, AcceptedID: item.ID}
		verified, err := view.VerifyStateCheckpoint(trust, reg, evidence)
		h.Time = verified.Time
		if err != nil || verified != h {
			blocked = errors.Join(err, errors.New("checkpoint differs from installed finalized record"))
			continue
		}
		if _, err := s.verifyArchives(ctx, progress, verified.H, verified.H); err != nil {
			return err
		}
		job, err := view.PrepareStateRotation(ctx, trust, reg, evidence)
		if err != nil {
			return err
		}
		return errors.Join(s.publishStateRotation(ctx, job), job.Close())
	}
	if blocked != nil {
		return blocked
	}
	return errors.New("waiting for an eligible finalized checkpoint and dual-archive Witness coverage")
}

func (s *service) publishStateRotation(ctx context.Context, job *metisnode.StateRotation) error {
	// Requests may acquire the coordinator. Drain them before acquiring it.
	s.historyReaders.Lock()
	defer s.historyReaders.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	publish := func() (func() error, error) { return s.node.PublishStateRotation(ctx, job) }
	if s.pool != nil {
		return s.pool.SwitchState(publish)
	}
	cleanup, err := publish()
	if cleanup != nil {
		err = errors.Join(err, cleanup())
	}
	return err
}

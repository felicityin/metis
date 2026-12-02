package devnet

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/p2p"
	"github.com/metisl2/metis/protocol"
)

type publicEvidence struct {
	Push, LargePull, Announcements              uint64
	Headers                                     uint64
	ActiveOpen, ActiveSelection, ActiveRecovery uint64
	Selection, Recovery                         p2p.AuctionRef
	LastActiveHeight, ObservedParent            uint64
	HistoryPeer                                 string
	FirstSource                                 string
	FirstSourceThrough                          uint64
}

func (s *service) startPublic(ctx context.Context, c config) error {
	if s.pool == nil {
		s.auctionOut = p2p.NewAuctionPublisher(s.gateways)
		s.workers.Go(func() { s.auctionOut.Run(ctx, s.host, &s.active) })
		return nil
	}
	s.events = make(chan common.Hash, 128)
	s.wake = make(chan struct{}, 1)
	s.pool.OnAdmission = func(h common.Hash) {
		select {
		case s.events <- h:
		default:
		}
	}
	var seeds []peer.AddrInfo
	var gateways []peer.ID
	for _, addr := range c.Seeds {
		p, err := peer.AddrInfoFromString(addr)
		if err != nil {
			return err
		}
		seeds = append(seeds, *p)
		gateways = append(gateways, p.ID)
	}
	auctions := auctionSubscriber{s, gateways}
	if c.Listen != "" {
		mesh, err := s.host.JoinPublic(ctx, seeds, s.validateTransactionGossip, s.headerExchange().ValidateGossip, auctions.validate)
		if err != nil {
			return err
		}
		s.mesh = mesh

		s.active.Serve(s.host)
		if s.role == "" {
			s.host.ServeAuctionPublication(ctx, mesh.Auctions, s.acceptPublication)
		}
		s.headers = make(chan protocol.SignedHeader, p2p.HeaderPageSize)
		s.host.Handle(p2p.HeadersByRange, s.headerExchange().ServeRange)
	}
	s.serveTransactions(ctx)
	s.workers.Go(func() { s.propagate(ctx) })
	s.workers.Go(func() { s.discover(ctx, seeds, auctions) })
	return nil
}

func (s *service) propagate(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case h := <-s.headers:
			_ = s.mesh.PublishHeader(ctx, h)
		case hash := <-s.events:
			s.broadcastTransaction(ctx, hash)
		}
	}
}

type syncProgress struct {
	State  string
	Source peer.ID `json:",omitempty"`
	Reason string
}

const (
	waitingSource  = "waiting_source"
	waitingHeader  = "waiting_header"
	blockedHistory = "blocked_history"
	syncingHistory = "syncing"
	safetyHalt     = "safety_halt"
)

func (s *service) discover(ctx context.Context, seeds []peer.AddrInfo, auctions auctionSubscriber) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	cursors := map[peer.ID]common.Hash{}
	deadline := time.Now().Add(p2p.ArchiveLookupTimeout)
	var preferred peer.ID
	for ctx.Err() == nil {
		sources := s.publicSources(ctx, seeds, preferred, deadline)
		if s.role != "" {
			result := s.syncSources(ctx, sources)
			if result.State == safetyHalt {
				log.Printf("history synchronization halted: %s", result.Reason)
				return
			}
			if result.State == syncingHistory && slices.Contains(s.archives, result.Source) {
				preferred = result.Source
			}
		}
		s.refreshInventories(ctx, sources, cursors, auctions)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
	}
}

func (s *service) refreshInventories(ctx context.Context, sources []peer.ID, cursors map[peer.ID]common.Hash, auctions auctionSubscriber) {
	for _, id := range sources {
		if ctx.Err() != nil {
			return
		}
		if s.role != "" {
			if len(s.host.Network().ConnsToPeer(id)) == 0 {
				continue
			}
			auctions.refresh(ctx, id)
		}
		next := s.host.PullInventory(ctx, id, cursors[id], s.pullTransactions)
		if next == (common.Hash{}) {
			delete(cursors, id)
		} else {
			cursors[id] = next
		}
	}
}

// A responsive peer at the same head can coexist with another peer missing a required witness.
func (s *service) syncSources(ctx context.Context, sources []peer.ID) syncProgress {
	result := syncProgress{State: waitingSource, Reason: "discovering history sources"}
choose:
	for _, id := range sources {
		if ctx.Err() != nil {
			break
		}
		attempt := s.syncFrom(ctx, id)
		switch attempt.State {
		case safetyHalt, syncingHistory:
			result = attempt
			break choose
		case blockedHistory:
			if result.State != blockedHistory {
				result = attempt
			}
		case waitingHeader:
			if result.State != blockedHistory {
				result = attempt
			}
		case waitingSource:
			if result.Source == "" {
				result = attempt
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if result.State != safetyHalt && s.node.Halted() {
		result = syncProgress{State: safetyHalt, Reason: consensus.ErrSafetyHalt.Error()}
	}
	s.progress = result
	return result
}

func (s *service) syncFrom(ctx context.Context, id peer.ID) syncProgress {
	s.mu.Lock()
	if s.node.Halted() {
		s.mu.Unlock()
		return syncProgress{State: safetyHalt, Reason: consensus.ErrSafetyHalt.Error()}
	}
	s.progress = syncProgress{State: "checking_source", Source: id}
	s.mu.Unlock()
	if slices.Contains(s.archives, id) {
		if err := s.mesh.ConnectArchive(ctx, s.host, id); err != nil {
			return syncProgress{waitingSource, id, err.Error()}
		}
	}
	advanced, err := s.refreshPublicHistory(ctx, id)
	switch {
	case errors.Is(err, consensus.ErrSafetyHalt):
		return syncProgress{safetyHalt, id, err.Error()}
	case err != nil:
		if len(s.host.Network().ConnsToPeer(id)) == 0 {
			return syncProgress{waitingSource, id, err.Error()}
		}
		return syncProgress{blockedHistory, id, err.Error()}
	case advanced:
		return syncProgress{syncingHistory, id, ""}
	default:
		return syncProgress{waitingHeader, id, ""}
	}
}

func (s *service) publicSources(ctx context.Context, seeds []peer.AddrInfo, preferred peer.ID, discoveryDeadline time.Time) []peer.ID {
	var sources []peer.ID
	if s.mesh == nil {
		for _, g := range s.gateways {
			sources = append(sources, g.ID)
		}
		return sources
	}
	for _, seed := range seeds {
		attempt, cancel := context.WithTimeout(ctx, time.Second)
		_ = s.host.Connect(attempt, seed)
		cancel()
	}
	if len(s.archives) > 0 && s.mesh.Routing.RoutingTable().Size() == 0 && time.Now().Before(discoveryDeadline) {
		return nil
	}
	if preferred != "" {
		sources = append(sources, preferred)
	}
	for _, id := range s.archives {
		if id != preferred {
			sources = append(sources, id)
		}
	}
	for _, seed := range seeds {
		if !slices.Contains(sources, seed.ID) {
			sources = append(sources, seed.ID)
		}
	}
	for _, id := range s.mesh.InventoryPeers(s.host) {
		if !slices.Contains(sources, id) {
			sources = append(sources, id)
		}
	}
	return sources
}

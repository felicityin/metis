package devnet

import (
	"context"
	"errors"
	"log"

	"github.com/ethereum/go-ethereum/common"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/p2p"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/storage"
)

func (s *service) headerExchange() p2p.HeaderExchange {
	return p2p.HeaderExchange{
		Host: s.host, Head: s.commonHead, CheckOverlap: s.installedBlockID,
		Install: s.installPublicHeader, Gossip: s.acceptGossipHeader,
		BlockIDAt: s.BlockIDAt,
		ObserveNext: func(h protocol.SignedHeader) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.headerResult(s.node.ObserveNextHeader(h))
		},
		Range: func(q p2p.HeaderRangeRequest) ([]byte, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return q.EncodePage(s.node.Records())
		},
	}
}

func (s *service) commonHead() protocol.Head {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.node.Head()
}

// A conflicting signed observation revokes the host's cached route authority.
func (s *service) headerResult(err error) error {
	if errors.Is(err, consensus.ErrSafetyHalt) {
		s.host.Update(s.node.RouteAuthority())
	}
	return err
}

func (s *service) installedBlockID(h protocol.SignedHeader) (common.Hash, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.headerResult(s.node.CheckInstalledHeader(h)); err != nil {
		return common.Hash{}, err
	}
	return s.node.Records().BlockIDAt(h.Header.Height)
}

func (s *service) acceptGossipHeader(h protocol.SignedHeader) pubsub.ValidationResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.node.Halted() {
		return pubsub.ValidationIgnore
	}
	height := s.node.Head().H
	var err error
	switch {
	case h.Header.Height > 0 && h.Header.Height <= height:
		err = s.node.CheckInstalledHeader(h)
	case h.Header.Height == height+1:
		err = s.node.ObserveNextHeader(h)
		if err == nil {
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}
	default:
		return pubsub.ValidationIgnore
	}
	if err = s.headerResult(err); err != nil {
		if errors.Is(err, consensus.ErrInvalidSignedHeader) || errors.Is(err, consensus.ErrSafetyHalt) {
			return pubsub.ValidationReject
		}
		return pubsub.ValidationIgnore
	}
	s.evidence.Headers++
	return pubsub.ValidationAccept
}

// The sync coordinator holds the node lock across installation and evidence publication.
func (s *service) installPublicHeader(ctx context.Context, id peer.ID, h protocol.SignedHeader, b storage.ReplayBundle) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.install(ctx, b)
	if err == nil {
		if s.evidence.HistoryPeer != id.String() {
			log.Printf("history source %s at height %d", id, h.Header.Height)
		}
		s.progress = syncProgress{syncingHistory, id, ""}
		head, source := s.node.Head(), s.node.SourceStatus()
		log.Printf("installed history H=%d S=%d E=%d block=%s L1_slot=%d L1_execution=%d published=%s applied=%s", head.H, h.Header.Slot, head.E, head.BlockID, source.BeaconSlot, source.ExecutionNumber, source.Published, source.Applied)
		s.evidence.HistoryPeer = id.String()
		if h.Header.Height == 1 {
			s.evidence.FirstSource = id.String()
		}
		if s.evidence.FirstSource == id.String() && s.evidence.FirstSourceThrough+1 == h.Header.Height {
			s.evidence.FirstSourceThrough = h.Header.Height
		}
	}
	return err
}

func (s *service) refreshPublicHistory(ctx context.Context, id peer.ID) (bool, error) {
	before := s.commonHead().H
	err := s.headerExchange().SyncPage(ctx, id)
	return err == nil && s.commonHead().H > before, err
}

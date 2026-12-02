package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/da"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/protocol"
)

type commitSource struct {
	url    string
	domain protocol.BlockIDDomain
}

func (s commitSource) read(ctx context.Context, height uint64) (protocol.Head, []byte, error) {
	u := fmt.Sprintf("%s/committed/%d", strings.TrimRight(s.url, "/"), height)
	b, err := get(ctx, u, 2*protocol.MaxRecordBytes)
	if err != nil {
		return protocol.Head{}, nil, err
	}
	var entry struct {
		Head   protocol.Head
		Record []byte
	}
	if err = json.Unmarshal(b, &entry); err != nil {
		return protocol.Head{}, nil, err
	}
	if entry.Head.H != height {
		return protocol.Head{}, nil, errors.New("wrong source height")
	}
	if height != 0 {
		r, err := protocol.DecodeRecord(entry.Record)
		if err != nil {
			return protocol.Head{}, nil, err
		}
		root, err := protocol.HashTreeRoot(&r.Header)
		if err != nil {
			return protocol.Head{}, nil, err
		}
		expected := protocol.Head{H: r.Header.Height, E: r.Header.ExecutionHeight, Time: r.Header.Time, BlockID: common.Hash(protocol.DeriveBlockID(protocol.HeaderRoot(root), s.domain)), ConsensusRoot: r.Header.ConsensusRoot, ExecutionHash: r.Header.ExecutionHash, ExecutionRoot: r.Header.ExecutionRoot}
		if entry.Head != expected {
			return protocol.Head{}, nil, errors.New("record differs from installed source commit")
		}
	}
	return entry.Head, entry.Record, nil
}

func (s commitSource) next(ctx context.Context, height uint64) ([]byte, error) {
	for {
		_, raw, err := s.read(ctx, height)
		if !errors.Is(err, errNotAvailable) {
			return raw, err
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(time.Second):
		}
	}
}

func followCommand(db, source *string) *cobra.Command {
	cmd := &cobra.Command{Use: "follow", Args: cobra.NoArgs, Short: "Collect from a running local node and serve Prepared batches concurrently"}
	node := cmd.Flags().String("node", "", "source node administrative URL")
	route := cmd.Flags().String("route", "", "approved Ethereum deployment and reference CL/EL endpoints")
	addr := cmd.Flags().String("listen", "127.0.0.1:8080", "Prepared API listener")
	duration := cmd.Flags().Duration("duration", time.Minute, "maximum collecting time")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return follow(cmd.Context(), *db, *source, *node, *route, *addr, *duration)
	}
	return cmd
}

func follow(parent context.Context, dir, source, node, route, addr string, duration time.Duration) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	if dir == "" || node == "" {
		return errors.New("archive and node required")
	}
	img, err := genesis.BuildApproved(source, "contracts/out")
	if err != nil {
		return err
	}
	src := commitSource{node, protocol.BlockIDDomain(img.ConsensusProfile().BlockDomain)}
	anchor, _, err := src.read(ctx, 0)
	if err != nil {
		return err
	}
	g := img.Commitments
	if anchor.E != img.Execution.Number || anchor.BlockID != g.GenesisBlockID || anchor.ConsensusRoot != g.ConsensusStateRoot || anchor.ExecutionRoot != g.ExecutionStateRoot || anchor.ExecutionHash != g.ExecutionBlockHash || anchor.Time != img.Execution.Timestamp {
		return errors.New("source genesis mismatch")
	}
	a, err := da.OpenArchive(dir, false)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	installed := func(h uint64) (protocol.Head, error) { v, _, err := src.read(ctx, h); return v, err }
	routeHead := func(ctx context.Context) (common.Hash, protocol.Head, error) {
		return settlementRoute(ctx, route, source, img.ConsensusProfile().Instance, a, installed)
	}
	profile, accepted, err := routeHead(ctx)
	if err != nil {
		return err
	}
	head, err := a.CoveredHead(accepted, profile, src.domain, installed)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { defer close(done); cancel(serve(ctx, a, addr)) }()
	defer func() { cancel(nil); <-done }()
	for ctx.Err() == nil {
		if err := collectWhileCurrent(ctx, a, src, duration, head, profile, accepted, routeHead); err != nil {
			return err
		}
		profile, accepted, err = routeHead(ctx)
		if err != nil {
			return err
		}
		head, err = a.CoveredHead(accepted, profile, src.domain, installed)
		if err != nil {
			return err
		}
	}
	return context.Cause(ctx)
}

func collectWhileCurrent(ctx context.Context, a *da.Archive, src commitSource, duration time.Duration, head protocol.Head, profile common.Hash, accepted protocol.Head, routeHead func(context.Context) (common.Hash, protocol.Head, error)) error {
	// A changed parent invalidates the collecting path even while the
	// source is idle. Stable views leave its original timer running.
	collecting, stop := context.WithCancelCause(ctx)
	changed := errors.New("settlement parent changed")
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		poll := time.NewTicker(5 * time.Second)
		defer poll.Stop()
		for {
			select {
			case <-collecting.Done():
				return
			case <-poll.C:
				newProfile, next, e := routeHead(collecting)
				if e != nil {
					stop(e)
					return
				}
				if newProfile != profile || next != accepted {
					stop(changed)
					return
				}
			}
		}
	}()
	_, err := a.Collect(collecting, head, profile, src.domain, da.CollectionPolicy{Through: math.MaxUint64, MaxWait: duration, Compress: true}, src.next)
	stop(nil)
	<-watched
	cause := context.Cause(collecting)
	if errors.Is(cause, changed) {
		return nil
	}
	if cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

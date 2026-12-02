package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/executor/publication"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/l1source"
	"github.com/metisl2/metis/l1source/checkpoint"
	"github.com/metisl2/metis/protocol/bridge"
)

func (c proofConfig) routeWork() string {
	if c.EvidenceWork != "" {
		return c.EvidenceWork
	}
	return filepath.Dir(c.Network)
}

func frozenRoute(work string, image *genesis.Image) publication.RouteCheck {
	return func(ctx context.Context, f publication.FrozenEvidence) (*publication.Retirement, error) {
		post, err := frozenAccepted(work, image, f)
		if err != nil {
			return nil, err
		}
		id := common.Hash(f.Finality[:32])
		var output bytes.Buffer
		if err = verifyRegisteredID(ctx, &output, work, id, image.SourceAuthority(), 0); err != nil {
			return nil, err
		}
		var cut struct{ Execution common.Hash }
		if err = json.Unmarshal(output.Bytes(), &cut); err != nil {
			return nil, err
		}
		dispatcher, _ := image.RefundDispatchers()
		r, err := bridge.DecodeRootIdentity(f.Root)
		if err != nil {
			return nil, err
		}
		historical := r.SourceDomain != post.Outbox.Identity || r.RootGlobalCount != post.Outbox.Count
		payload := struct {
			StateRoot                common.Hash
			Historical               bool
			Block                    common.Hash
			Dispatcher               common.Address
			Root, Evidence, Finality hexutil.Bytes
		}{post.ExecutionRoot, historical, cut.Execution, dispatcher.Proxy.Account, f.Root, f.Evidence, f.Finality}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, "node", "tools/bridge/check-frozen-route.mjs", filepath.Join(work, "route.json")) // #nosec G204 G702 -- fixed script with one operator-owned deployment path; evidence goes via stdin.
		cmd.Stdin = bytes.NewReader(data)
		output.Reset()
		cmd.Stderr = &output
		cmd.Stdout = io.Discard
		if err = cmd.Run(); err != nil {
			return nil, fmt.Errorf("frozen route: %w: %s", err, output.String())
		}
		return nil, nil
	}
}

func frozenAccepted(work string, image *genesis.Image, f publication.FrozenEvidence) (checkpoint.VerifiedAccepted, error) {
	if len(f.Finality) < 96 {
		return checkpoint.VerifiedAccepted{}, errors.New("incomplete frozen finality")
	}
	route, ok := image.AcceptedRoute()
	if !ok {
		return checkpoint.VerifiedAccepted{}, errors.New("approved settlement route missing")
	}
	tag := crypto.Keccak256([]byte("METIS_ACCEPTED_V1"))
	if crypto.Keccak256Hash(tag, route.Network[:], route.Instance[:], f.Record) != f.Accepted {
		return checkpoint.VerifiedAccepted{}, errors.New("frozen record differs from AcceptedID")
	}
	id := common.Hash(f.Finality[:32])
	d := readyEvidence{AcceptedID: f.Accepted, Checkpoint: id, Height: f.Snapshot.Head.H}
	post, err := verifyDemandPostAnchor(work, image, d)
	if err != nil {
		return checkpoint.VerifiedAccepted{}, err
	}
	if err = f.Snapshot.MatchAccepted(post); err != nil {
		return checkpoint.VerifiedAccepted{}, errors.Join(l1source.ErrFinalityConflict, err)
	}
	return post, nil
}

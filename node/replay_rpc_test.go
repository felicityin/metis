package node

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/rawdb"
	elstate "github.com/ethereum/go-ethereum/core/state"
	gethrpc "github.com/ethereum/go-ethereum/rpc"

	"github.com/metisl2/metis/execution"
	"github.com/metisl2/metis/internal/testgenesis"
	metisrpc "github.com/metisl2/metis/rpc"
	"github.com/metisl2/metis/storage"
)

// replayedSource is a node that installed the first heights of the source
// history archive. Its height 1 is a NORMAL.
func replayedSource(t *testing.T, last uint64) *Node {
	t.Helper()
	dir := archivedSourceDirectory(t)
	n := installed(t, t.TempDir(), testgenesis.ApprovedFrom(t, dir))
	t.Cleanup(func() { _ = n.Close() })
	if err := n.ReplayDirectory(t.Context(), dir, last, nil); err != nil {
		t.Fatal(err)
	}
	return n
}

// The replay record, input and Witness of an installed height are installed
// rows: they are served while no state generation can be opened. The parent
// openings need the state of the height.
func TestReplayRowsWithoutStateGeneration(t *testing.T) {
	t.Parallel()
	n := replayedSource(t, 1)
	busy := errors.New("no state generation")
	open := func(context.Context) (metisrpc.InstalledView, func(), error) { return nil, nil, busy }
	server := gethrpc.NewServer()
	t.Cleanup(server.Stop)

	for _, api := range metisrpc.APIs(n.InstalledView, open, nil, nil, nil) {
		if err := server.RegisterName(api.Namespace, api.Service); err != nil {
			t.Fatal(err)
		}
	}
	client := gethrpc.DialInProc(server)
	t.Cleanup(client.Close)

	var record hexutil.Bytes
	if err := client.CallContext(t.Context(), &record, "metis_getReplayRecord", hexutil.Uint64(1)); err != nil || len(record) == 0 {
		t.Fatalf("replay record: %v", err)
	}
	var in metisrpc.ReplayInput
	if err := client.CallContext(t.Context(), &in, "metis_getReplayInput", hexutil.Uint64(1)); err != nil || in.Header == nil {
		t.Fatalf("replay input: %v", err)
	}
	var part hexutil.Bytes
	if err := client.CallContext(t.Context(), &part, "metis_getReplayWitness", hexutil.Uint64(1), hexutil.Uint64(0)); err != nil || len(part) == 0 {
		t.Fatalf("replay witness: %v", err)
	}
	err := client.CallContext(t.Context(), new(metisrpc.ReplayParent), "metis_getReplayParent", hexutil.Uint64(1))
	if err == nil || !strings.Contains(err.Error(), busy.Error()) {
		t.Fatalf("replay parent opened no state: %v", err)
	}
}

// A height whose installed execution header is gone is missing history, which
// a client tells from other failures by its error code.
func TestReplayMissingHeaderCode(t *testing.T) {
	t.Parallel()
	n := replayedSource(t, 1)
	server, err := metisrpc.NewServer(n.InstalledView, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	client := gethrpc.DialInProc(server)
	t.Cleanup(client.Close)
	calls := map[string]any{
		"metis_getReplayInput":  new(metisrpc.ReplayInput),
		"metis_getReplayParent": new(metisrpc.ReplayParent),
	}

	for method, out := range calls {
		if err := client.CallContext(t.Context(), out, method, hexutil.Uint64(1)); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	head := n.Head()
	rawdb.DeleteHeader(n.el, head.ExecutionHash, head.E)

	for method, out := range calls {
		err := client.CallContext(t.Context(), out, method, hexutil.Uint64(1))
		coded, ok := errors.AsType[gethrpc.Error](err)
		if !ok || coded.ErrorCode() != storage.HistoryUnavailableCode {
			t.Fatalf("%s without its header: %v", method, err)
		}
	}
}

// The state of the height is opened under the context of the request, so a
// request cancelled while it waits for that state stops waiting.
func TestReplayParentCancellation(t *testing.T) {
	t.Parallel()
	n := replayedSource(t, 1)
	ctx, cancel := context.WithCancelCause(t.Context())
	stopped := errors.New("request cancelled")
	var seen error
	view := n.InstalledView()
	view.Chain = execution.NewChain(n.History(), storage.NewExecution(n.el, n.cl), func(inner context.Context, _ common.Hash) (*elstate.StateDB, error) {
		cancel(stopped)
		if seen = context.Cause(inner); seen == nil {
			return nil, errors.New("the lookup did not see the cancellation")
		}
		return nil, seen
	}, n.image.Execution.Number, n.image.Schedule)

	if _, err := view.ReplayParent(ctx, 1); !errors.Is(err, stopped) || !errors.Is(seen, stopped) {
		t.Fatalf("cancellation did not reach the state lookup: %v, %v", err, seen)
	}
}

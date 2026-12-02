package rpc

import (
	"context"
	"errors"
	"testing"

	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

func TestWitnessRPCPreCanceled(t *testing.T) {
	api := &debugAPI{slots: make(traceSlots, maxConcurrentTraces)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := api.ExecutionWitness(ctx, gethrpc.BlockNumberOrHash{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("whole witness: %v", err)
	}
	if _, err := api.TransactionPrefixWitness(ctx, gethrpc.BlockNumberOrHash{}, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("prefix witness: %v", err)
	}
	if len(api.slots) != 0 {
		t.Fatal("canceled witness queries consumed trace capacity")
	}
}

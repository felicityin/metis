package node

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/metisl2/metis/internal/testgenesis"
	"github.com/metisl2/metis/protocol"
	metisrpc "github.com/metisl2/metis/rpc"
	"github.com/metisl2/metis/txpool"
)

func TestTraceBlockHashHistory(t *testing.T) {
	t.Parallel()
	img := testgenesis.Approved(t)
	n := installed(t, t.TempDir(), img)
	t.Cleanup(func() { _ = n.Close() })
	validator := validatorSigner(t, t.TempDir(), 1)
	sequencer := sequencerSigner(t, t.TempDir(), 2)
	t.Cleanup(func() { _ = errors.Join(validator.Close(), sequencer.Close()) })
	ctx := t.Context()
	genesis := n.Head()
	clock := testClock(genesis.Time)
	install := func(txs ...[]byte) protocol.Head {
		t.Helper()
		raw, err := n.Produce(ctx, &clock, validator, sequencer, protocol.Input{BidGwei: 1, Transactions: txs})
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Import(ctx, raw); err != nil {
			t.Fatal(err)
		}
		return n.Head()
	}
	first := install()
	install()
	install()

	// Return the genesis hash, preceded by a STOP byte so the init code also
	// represents a valid deployment regardless of the hash prefix.
	init := binary.BigEndian.AppendUint64([]byte{0x67}, genesis.E) // PUSH8 <height>
	init = append(init, 0x40, 0x60, 0x01, 0x52, 0x60, 0x21, 0x5f, 0xf3)
	key, err := crypto.ToECDSA(common.LeftPadBytes([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	from := crypto.PubkeyToAddress(key.PublicKey)
	parent := n.CurrentHeader()
	db, err := n.ExecutionChain().StateAt(parent.Root, parent.Number, parent.Time)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := types.SignNewTx(key, types.LatestSigner(img.Execution.Config), &types.DynamicFeeTx{
		ChainID: img.Execution.Config.ChainID, Nonce: db.GetNonce(from), Data: init, Gas: 5_000_000,
		GasTipCap: big.NewInt(3), GasFeeCap: big.NewInt(2_000_000_000),
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := tx.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	head := install(raw)
	pool, err := txpool.New(n.InstalledView, common.Address{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	server, err := metisrpc.NewServer(n.InstalledView, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	client := rpc.DialInProc(server)
	t.Cleanup(client.Close)

	cfg := map[string]string{"tracer": "callTracer"}
	type frame struct{ Output hexutil.Bytes }
	var single, call frame
	var block []struct{ Result frame }
	want := append([]byte{0}, genesis.ExecutionHash[:]...)
	if err := client.CallContext(ctx, &single, "debug_traceTransaction", tx.Hash(), cfg); err != nil || !bytes.Equal(single.Output, want) {
		t.Fatalf("single trace ancestor: %x (%v)", single.Output, err)
	}
	if err := client.CallContext(ctx, &block, "debug_traceBlockByHash", head.ExecutionHash, cfg); err != nil || len(block) != 1 || !bytes.Equal(block[0].Result.Output, want) {
		t.Fatalf("block trace ancestor: %+v (%v)", block, err)
	}
	args := map[string]hexutil.Bytes{"data": init}
	if err := client.CallContext(ctx, &call, "debug_traceCall", args, head.ExecutionHash, cfg); err != nil || !bytes.Equal(call.Output, want) {
		t.Fatalf("simulation ancestor: %x (%v)", call.Output, err)
	}

	// The missing header is only needed by BLOCKHASH, beyond the headers
	// required to open the execution parent and reconstruct the L1 projection.
	rawdb.DeleteHeader(n.el, first.ExecutionHash, first.E)
	for _, q := range []struct {
		method string
		params []any
	}{
		{"debug_traceTransaction", []any{tx.Hash(), cfg}},
		{"debug_traceBlockByHash", []any{head.ExecutionHash, cfg}},
		{"debug_traceCall", []any{args, head.ExecutionHash, cfg}},
	} {
		var result any
		err := client.CallContext(ctx, &result, q.method, q.params...)
		if err == nil || err.Error() != "BLOCKHASH ancestor unavailable at execution height 0" {
			t.Fatalf("%s with absent ancestor: %v (%v)", q.method, result, err)
		}
	}
}

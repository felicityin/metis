package scheduler

import (
	"math/big"
	"testing"
	"time"

	"github.com/metisl2/metis/executor/txmanager"
	"github.com/metisl2/metis/protocol/bridge"

	"github.com/ethereum/go-ethereum/common"
)

func TestWaitingPrefixDoesNotBlockLaterMessages(t *testing.T) {
	dir := t.TempDir()
	domain := common.HexToHash("0x01")
	now := time.Unix(100, 0)
	account := txmanager.Domain{Genesis: common.HexToHash("0x01"), ChainID: big.NewInt(1), Sender: common.HexToAddress("0x09")}
	q, err := OpenQueue(dir, account)
	if err != nil {
		t.Fatal(err)
	}
	if err = q.Discover(domain, 3, 2, now); err != nil {
		t.Fatal(err)
	}
	rows, err := q.Ready(domain, now, 4)
	if err != nil || len(rows) != 2 || rows[0].Nonce != 0 || rows[1].Nonce != 1 {
		t.Fatal(rows, err)
	}
	later := now.Add(time.Minute)
	if err = q.Update(domain, rows[0], &later, nil, nil); err != nil {
		t.Fatal(err)
	}
	txNonce := uint64(7)
	if err = q.Update(domain, rows[1], &later, &txNonce, nil); err != nil {
		t.Fatal(err)
	}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	rotated := account
	rotated.Sender = common.HexToAddress("0x0b")
	other, err := OpenQueue(dir, rotated)
	if err != nil {
		t.Fatal(err)
	}
	if err = other.Discover(domain, 3, 3, now); err != nil {
		t.Fatal(err)
	}
	newRows, err := other.Ready(domain, now, 3)
	if err != nil || len(newRows) != 3 || newRows[1].TransactionNonce != nil {
		t.Fatal("new operator inherited old signed nonce", err)
	}
	_ = other.Close()
	q, err = OpenQueue(dir, account)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = q.Close() }()
	if err = q.Discover(domain, 3, 2, now); err != nil {
		t.Fatal(err)
	}
	rows, err = q.Ready(domain, now, 4)
	if err != nil || len(rows) != 1 || rows[0].Nonce != 2 {
		t.Fatal("later source nonce hidden by waiting prefix", rows, err)
	}
	if err = q.Update(domain, rows[0], nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err = q.Ready(domain, later, 4)
	if err != nil || len(rows) != 2 || rows[0].TransactionNonce != nil || rows[1].TransactionNonce == nil || *rows[1].TransactionNonce != 7 {
		t.Fatal("unresolved liabilities lost on restart", rows, err)
	}
	if err = q.Discover(domain, 2, 2, later); err == nil {
		t.Fatal("accepted regressing authenticated count")
	}
}

func TestTerminalMessageKind(t *testing.T) {
	for _, tc := range []struct {
		kind  uint8
		word  Outcome
		valid bool
	}{
		{bridge.GenericCallKind, Unconsumed, true}, {bridge.AssetTransferKind, Unconsumed, true},
		{bridge.GenericCallKind, Succeeded, true}, {bridge.AssetTransferKind, Succeeded, true},
		{bridge.GenericCallKind, GenericFailedFinal, true}, {bridge.AssetTransferKind, FailedFinal, true},
		{bridge.AssetTransferKind, GenericFailedFinal, false}, {bridge.GenericCallKind, FailedFinal, false},
	} {
		got, err := MessageOutcome(tc.kind, new(big.Int).SetUint64(uint64(tc.word)))
		if (err == nil) != tc.valid || tc.valid && got != tc.word {
			t.Fatal(tc, got, err)
		}
	}
}

package indexer

import (
	"encoding/binary"
	"math/big"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/v2"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/metisl2/metis/genesis"
)

func TestUpgradeBindsCanonicalTransaction(t *testing.T) {
	proxy := common.HexToAddress("0x03")
	next := common.HexToAddress("0x09")
	route := genesis.BridgeProxy{Proxy: genesis.BridgeDeployment{Account: proxy}, Implementation: genesis.BridgeDeployment{Account: next}}
	h := &types.Header{Number: big.NewInt(8)}
	tx := types.NewTx(&types.LegacyTx{Nonce: 5})
	receipt := &types.Receipt{Status: types.ReceiptStatusSuccessful, Logs: []*types.Log{{Address: proxy, Topics: []common.Hash{upgradedEvent, common.BytesToHash(next[:])}}}}
	up := DeploymentUpgrade{Proxy: proxy, Implementation: next, BlockHash: h.Hash(), TransactionHash: tx.Hash(), BlockNumber: 8}
	txs, receipts := types.Transactions{tx}, types.Receipts{receipt}
	if err := checkDeploymentChange(h, txs, receipts, route, &up); err != nil {
		t.Fatal(err)
	}
	bad := up
	bad.TransactionHash = common.Hash{}
	if err := checkDeploymentChange(h, txs, receipts, route, &bad); err == nil || !strings.Contains(err.Error(), "transaction mismatch") {
		t.Fatal(err)
	}
	bad = up
	bad.BlockHash = common.Hash{}
	if err := checkDeploymentChange(h, txs, receipts, route, &bad); err == nil || !strings.Contains(err.Error(), "transaction mismatch") {
		t.Fatal(err)
	}
	if err := checkDeploymentChange(h, nil, nil, route, &up); err == nil || !strings.Contains(err.Error(), "missing approved") {
		t.Fatal(err)
	}
	receipt.Logs[0].Topics[1] = common.BytesToHash(proxy[:])
	if err := checkDeploymentChange(h, txs, receipts, route, nil); err == nil || !strings.Contains(err.Error(), "unapproved") {
		t.Fatal(err)
	}
}

func TestUpgradeApprovalCannotRewriteIndexedHistory(t *testing.T) {
	idx, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	u := DeploymentUpgrade{BlockNumber: 10, Proxy: common.HexToAddress("0x03")}
	if err = idx.storeUpgrade(common.HexToHash("0x04"), u); err != nil {
		t.Fatal(err)
	}
	if err = idx.db.Set(binary.BigEndian.AppendUint64([]byte("e2m/height/"), 10), []byte("{}"), pebble.Sync); err != nil {
		t.Fatal(err)
	}
	if err = idx.storeUpgrade(common.HexToHash("0x04"), u); err != nil {
		t.Fatal("persisted approval must be idempotent", err)
	}
	u.Proxy = common.HexToAddress("0x04")
	if err = idx.storeUpgrade(common.HexToHash("0x04"), u); err == nil || !strings.Contains(err.Error(), "already indexed") {
		t.Fatal(err)
	}
}

func TestEarlierUpgradePreservesNextApprovedPredecessor(t *testing.T) {
	idx, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	network := common.Hash{1}
	u := DeploymentUpgrade{BlockNumber: 20, Proxy: common.Address{2}, Previous: genesis.BridgeDeployment{Account: common.Address{3}, CodeHash: common.Hash{4}}}
	if err = idx.storeUpgrade(network, u); err != nil {
		t.Fatal(err)
	}
	earlier := DeploymentUpgrade{BlockNumber: 10, Proxy: u.Proxy, Implementation: common.Address{5}, NewCodeHash: u.Previous.CodeHash}
	if err = idx.storeUpgrade(network, earlier); err == nil || !strings.Contains(err.Error(), "next upgrade") {
		t.Fatal("broke the later approval", err)
	}
	earlier.Implementation = u.Previous.Account
	if err = idx.storeUpgrade(network, earlier); err != nil {
		t.Fatal(err)
	}
}

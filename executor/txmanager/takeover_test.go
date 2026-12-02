package txmanager

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/txpool"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/eth/ethconfig"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/ethclient/simulated"
	"github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/params"

	"github.com/metisl2/metis/executor/signer"
	"github.com/metisl2/metis/internal/signing"
)

const takeoverMode = "METIS_TEST_LOCAL_TAKEOVER"

type interruptedSigner struct {
	Backend
	hash common.Hash
}

func (s *interruptedSigner) SignTx(ctx context.Context, tx *types.Transaction, rules types.Signer) (*types.Transaction, error) {
	signed, err := s.Backend.SignTx(ctx, tx, rules)
	if err != nil {
		return nil, err
	}
	s.hash = signed.Hash()
	return nil, errors.New("lost successful signing response")
}

func takeoverPolicy(context.Context, View, Intent, *types.Transaction) (*SpendingApproval, error) {
	return nil, nil
}

func TestLocalKeystoreTakeover(t *testing.T) {
	if mode := os.Getenv(takeoverMode); mode != "" {
		runTakeoverCoordinator(t, mode)
		return
	}
	for _, boundary := range []string{"broadcast", "signature"} {
		t.Run(boundary, func(t *testing.T) { localTakeover(t, boundary) })
	}
}

func localTakeover(t *testing.T, boundary string) {
	ctx := t.Context()
	root := t.TempDir()
	old := keystore.NewKeyStore(filepath.Join(root, "old"), keystore.LightScryptN, keystore.LightScryptP)
	account, err := old.NewAccount("old")
	if err != nil {
		t.Fatal(err)
	}
	if err = old.Unlock(account, "old"); err != nil {
		t.Fatal(err)
	}
	// Keep the unix socket path short under long platform temporary paths.
	sockDir, err := os.MkdirTemp("", "m7")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "ipc")
	backend := simulated.NewBackend(types.GenesisAlloc{account.Address: {Balance: big.NewInt(params.Ether)}}, func(n *node.Config, _ *ethconfig.Config) { n.IPCPath = socket })
	t.Cleanup(func() { _ = backend.Close() })
	genesis, err := backend.Client().HeaderByNumber(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := backend.Client().ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	domain := Domain{Genesis: genesis.Hash(), ChainID: id, Sender: account.Address, AllowReorg: true}
	chain := &lostResponse{Chain: backend.Client().(Chain), lose: true}
	oldKey := signer.Transaction{Key: signing.Keystore{Store: old, Account: account}}
	lost := &interruptedSigner{Backend: oldKey}
	var signing Backend = oldKey
	if boundary == "signature" {
		signing = lost
	}
	dir := filepath.Join(root, "journal")
	m, err := Open(dir, domain, chain, signing, takeoverPolicy)
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x2000")
	tx := types.NewTx(&types.DynamicFeeTx{ChainID: id, Gas: params.TxGas, GasFeeCap: big.NewInt(3 * params.GWei), GasTipCap: big.NewInt(params.GWei), To: &to, Value: big.NewInt(9)})
	intent := Intent{Purpose: "execute", Authorization: common.Hash{1}, Profile: common.Hash{2}, Messages: []common.Hash{{3}}}
	hash, err := m.Submit(ctx, View{genesis}, intent, tx, false)
	if err == nil {
		t.Fatal("lost response was not observed")
	}
	if boundary == "signature" {
		hash = lost.hash
	}
	if hash == (common.Hash{}) {
		t.Fatal("original signer did not produce a transaction")
	}

	child := func(mode string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLocalKeystoreTakeover$")
		cmd.Env = append(os.Environ(), takeoverMode+"="+mode, "METIS_TEST_TAKEOVER_DIR="+root, "METIS_TEST_TAKEOVER_IPC="+socket, "METIS_TEST_TAKEOVER_SENDER="+account.Address.Hex())
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("takeover %s: %s: %v", mode, output, err)
		}
	}
	child("contend")
	newKey, err := old.Export(account, "old", "new")
	if err != nil {
		t.Fatal(err)
	}
	replacement := keystore.NewKeyStore(filepath.Join(root, "new"), keystore.LightScryptN, keystore.LightScryptP)
	if _, err = replacement.Import(newKey, "new", "new"); err != nil {
		t.Fatal(err)
	}
	if err = old.Lock(account.Address); err != nil {
		t.Fatal(err)
	}
	if err = old.Delete(account, "old"); err != nil {
		t.Fatal(err)
	}
	if _, err = oldKey.SignTx(ctx, tx, types.LatestSignerForChainID(id)); !errors.Is(err, keystore.ErrLocked) {
		t.Fatal("old unlocked signer still available", err)
	}
	if err = old.Unlock(account, "old"); !errors.Is(err, keystore.ErrNoMatch) {
		t.Fatal("old process could recover its encrypted key", err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	child(boundary)
	backend.Commit()
	m, err = Open(dir, domain, chain, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	head, err := backend.Client().HeaderByNumber(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := m.Reconcile(ctx, View{head}); err != nil || next != 1 {
		t.Fatal("unexpected reconciled nonce", next, err)
	}
	r, err := m.Record(0)
	if err != nil || len(r.Versions) != 1 || r.Included == nil || r.Included.Hash != hash || r.Included.Status != types.ReceiptStatusSuccessful {
		t.Fatal("takeover changed payment", r, err)
	}
}

func runTakeoverCoordinator(t *testing.T, mode string) {
	ctx := t.Context()
	root := os.Getenv("METIS_TEST_TAKEOVER_DIR")
	c, err := ethclient.DialContext(ctx, os.Getenv("METIS_TEST_TAKEOVER_IPC"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	genesis, err := c.HeaderByNumber(ctx, big.NewInt(0))
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	domain := Domain{Genesis: genesis.Hash(), ChainID: id, AllowReorg: true, Sender: common.HexToAddress(os.Getenv("METIS_TEST_TAKEOVER_SENDER"))}
	dir := filepath.Join(root, "journal")
	if mode == "contend" {
		m, err := Open(dir, domain, c, nil, nil)
		if err == nil {
			_ = m.Close()
			t.Fatal("second process acquired active journal")
		}
		if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EACCES) {
			t.Fatal("unexpected reason for rejection", err)
		}
		return
	}
	ks := keystore.NewKeyStore(filepath.Join(root, "new"), keystore.LightScryptN, keystore.LightScryptP)
	accounts := ks.Accounts()
	if len(accounts) != 1 || accounts[0].Address != domain.Sender {
		t.Fatal("wrong replacement key")
	}
	if err = ks.Unlock(accounts[0], "new"); err != nil {
		t.Fatal(err)
	}
	signing := &observedSigner{backend: signer.Transaction{Key: signing.Keystore{Store: ks, Account: accounts[0]}}}
	m, err := Open(dir, domain, c, signing, takeoverPolicy)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	before, err := m.Record(0)
	if err != nil || len(before.Versions) != 1 {
		t.Fatal("missing existing nonce", err)
	}
	v := before.Versions[0]
	if v.SigningAttempts != 1 || (mode == "signature") != (len(v.Raw) == 0) {
		t.Fatal("invalid signing boundary", v)
	}
	var unsigned types.Transaction
	if err = unsigned.UnmarshalBinary(v.Unsigned); err != nil {
		t.Fatal(err)
	}
	view := View{genesis}
	if next, err := m.Reconcile(ctx, view); err != nil || next != unsigned.Nonce() {
		t.Fatal("unexpected nonce before takeover", next, err)
	}
	hash, err := m.Submit(ctx, view, before.Intent, &unsigned, false)
	if err != nil && (mode != "broadcast" || hash != v.Hash || err.Error() != txpool.ErrAlreadyKnown.Error()) {
		t.Fatal(err)
	}
	after, err := m.Record(0)
	if err != nil || after.ID != before.ID || len(after.Versions) != 1 || after.Versions[0].Digest != v.Digest || after.Versions[0].Hash != hash {
		t.Fatal("changed intent or signing request", err)
	}
	result := after.Versions[0]
	if mode == "broadcast" {
		if signing.calls != 0 || !bytes.Equal(result.Raw, v.Raw) || result.Attempts != 2 {
			t.Fatal("existing signed transaction was not replayed")
		}
	} else if signing.calls != 1 || result.SigningAttempts != 2 || result.Attempts != 1 {
		t.Fatal("unknown request was not recovered once")
	}
	exposure := after.PendingExposure()
	var unknown uint64
	if mode == "signature" {
		unknown = 1
	}
	if exposure.UnknownSignatures != unknown {
		t.Fatal("lost signing liability", exposure)
	}
}

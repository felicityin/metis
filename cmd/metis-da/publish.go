package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind/v2"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/txpool/blobpool"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/da"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/storage"
)

var errNotAvailable = errors.New("requested object is unavailable")

var errObjectTooLarge = errors.New("read exceeds object limit")

func get(ctx context.Context, url string, maxBytes int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotAvailable
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if len(b) > maxBytes {
		return nil, errObjectTooLarge
	}
	return b, err
}

func publishCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "publish BATCH_ID", Args: cobra.ExactArgs(1), Short: "Publish one frozen Blob position using an authorized Fulu account"}
	f := cmd.Flags()
	url := f.String("prepared", "", "Prepared API URL")
	endpoint := f.String("el", "", "Ethereum execution RPC")
	target := f.String("contract", "", "approved L1Settlement address")
	keyfile := f.String("key", "", "publisher private key file")
	journal := f.String("journal", "", "publisher transaction journal")
	index := f.Uint32("index", 0, "Manifest blob offset")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return publish(cmd.Context(), args[0], *url, *endpoint, *target, *keyfile, *journal, *index)
	}

	return cmd
}

func readPublication(ctx context.Context, url string, id common.Hash, index uint32, observation *publicationObservation) (*types.BlobTxSidecar, []byte, error) {
	base := strings.TrimRight(url, "/") + "/batches/" + id.Hex()
	b, err := get(ctx, base, da.MaxBatchBytes)
	if err != nil {
		return nil, nil, err
	}
	var p da.Prepared
	if err = json.Unmarshal(b, &p); err != nil {
		return nil, nil, err
	}
	got, err := p.Manifest.ID()
	if err != nil || got != id || uint64(index) >= uint64(len(p.Manifest.BlobVersionedHashes)) {
		return nil, nil, errors.New("wrong prepared manifest or index")
	}
	var blob kzg4844.Blob
	b, err = get(ctx, fmt.Sprintf("%s/blobs/%d", base, index), len(blob))
	if err != nil {
		return nil, nil, err
	}
	if len(b) != len(blob) {
		return nil, nil, errors.New("invalid blob extent")
	}
	copy(blob[:], b)
	c, err := kzg4844.BlobToCommitment(&blob)
	if err != nil {
		return nil, nil, err
	}
	sidecar := types.NewBlobTxSidecar(types.BlobSidecarVersion0, []kzg4844.Blob{blob}, []kzg4844.Commitment{c}, nil)
	hashes := sidecar.BlobHashes()
	if hashes[0] != p.Manifest.BlobVersionedHashes[index] {
		return nil, nil, errors.New("prepared blob differs from indexed hash")
	}
	if err = sidecar.ToV1(); err != nil {
		return nil, nil, err
	}
	contract, err := registryABI()
	if err != nil {
		return nil, nil, err
	}
	m, err := p.Manifest.ABIEncode()
	if err != nil {
		return nil, nil, err
	}
	data, err := contract.Pack("publishDA", id, index, uint32(1), m)
	if err != nil {
		return nil, nil, err
	}
	observation.PreparedAt = p.PreparedAt
	observation.BatchBlobCount = len(p.Manifest.BlobVersionedHashes)
	return sidecar, data, nil
}

type publicationState uint8

const (
	newPublication publicationState = iota
	retrySigned
	nonceConsumed
	included
)

func pending(ctx context.Context, store ethdb.KeyValueReader, task []byte, client *ethclient.Client, sender common.Address, id common.Hash, index uint32, observation *publicationObservation) (*types.Transaction, publicationState, error) {
	found, err := store.Has(task)
	if err != nil || !found {
		return nil, newPublication, err
	}
	raw, err := store.Get(task)
	if err != nil {
		return nil, newPublication, err
	}
	tx := new(types.Transaction)
	if err = tx.UnmarshalBinary(raw); err != nil {
		return nil, newPublication, err
	}
	receipt, err := client.TransactionReceipt(ctx, tx.Hash())
	if err == nil {
		if receipt.Status == types.ReceiptStatusSuccessful {
			ok, err := registeredReceipt(ctx, client, receipt, tx, id, index)
			if err != nil {
				return nil, newPublication, err
			}
			if ok {
				observation.reconcile(receipt)
				return tx, included, nil
			}
		}
		observation.reconcile(nil)
		return tx, nonceConsumed, nil
	}
	if !errors.Is(err, ethereum.NotFound) {
		return nil, newPublication, err
	}
	nonce, err := client.NonceAt(ctx, sender, nil)
	if err != nil {
		return nil, newPublication, err
	}
	observation.reconcile(nil)
	if nonce > tx.Nonce() {
		return tx, nonceConsumed, nil
	}
	return tx, retrySigned, nil
}

func signPublication(ctx context.Context, client *ethclient.Client, key *ecdsa.PrivateKey, to common.Address, data []byte, sidecar *types.BlobTxSidecar, chain *big.Int, prior *types.Transaction) (*types.Transaction, error) {
	sender := crypto.PubkeyToAddress(key.PublicKey)
	hashes := sidecar.BlobHashes()
	nonce, err := client.PendingNonceAt(ctx, sender)
	if err != nil {
		return nil, err
	}
	tip, err := client.SuggestGasTipCap(ctx)
	if err != nil {
		return nil, err
	}
	head, err := client.HeaderByNumber(ctx, nil)
	if err != nil {
		return nil, err
	}
	cap := new(big.Int).Add(new(big.Int).Lsh(head.BaseFee, 1), tip)
	fee, err := client.BlobBaseFee(ctx)
	if err != nil {
		return nil, err
	}
	reuse := prior != nil && head.BaseFee.Cmp(prior.GasFeeCap()) <= 0 && fee.Cmp(prior.BlobGasFeeCap()) <= 0
	fee.Lsh(fee, 1)
	if reuse {
		tip, cap, fee = prior.GasTipCap(), prior.GasFeeCap(), prior.BlobGasFeeCap()
	} else if prior != nil {
		nonce = prior.Nonce()
		tip = replacementCap(tip, prior.GasTipCap())
		cap = replacementCap(cap, prior.GasFeeCap())
		fee = replacementCap(fee, prior.BlobGasFeeCap())
	}
	gas, err := client.EstimateGas(ctx, ethereum.CallMsg{From: sender, To: &to, Data: data, GasTipCap: tip, GasFeeCap: cap, BlobGasFeeCap: fee, BlobHashes: hashes})
	if err != nil {
		return nil, err
	}
	if reuse {
		return prior, nil
	}
	return types.SignNewTx(key, types.LatestSignerForChainID(chain), &types.BlobTx{ChainID: uint256.MustFromBig(chain), Nonce: nonce, GasTipCap: uint256.MustFromBig(tip), GasFeeCap: uint256.MustFromBig(cap), Gas: gas + params.TxGas, To: to, Value: new(uint256.Int), Data: data, BlobFeeCap: uint256.MustFromBig(fee), BlobHashes: hashes, Sidecar: sidecar})
}

func publish(parent context.Context, batchID, url, endpoint, target, keyfile, journal string, index uint32) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	var id common.Hash
	if err := id.UnmarshalText([]byte(batchID)); err != nil {
		return err
	}
	if !common.IsHexAddress(target) || journal == "" {
		return errors.New("contract and journal required")
	}
	to := common.HexToAddress(target)
	client, err := ethclient.DialContext(ctx, endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	chain, err := client.ChainID(ctx)
	if err != nil {
		return err
	}
	key, err := crypto.LoadECDSA(keyfile)
	if err != nil {
		return err
	}
	sender := crypto.PubkeyToAddress(key.PublicKey)
	origin, err := client.HeaderByNumber(ctx, big.NewInt(0))
	if err != nil {
		return err
	}
	store, err := storage.OpenSignerJournal(filepath.Join(journal, origin.Hash().Hex(), to.Hex(), sender.Hex()))
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	task := []byte(fmt.Sprintf("%s/%d", id, index))
	observation := publicationObservation{BatchID: id, Index: index, Publisher: sender}
	if err := observation.load(store); err != nil {
		return err
	}
	tx, state, err := pending(ctx, store, task, client, sender, id, index, &observation)
	if err != nil {
		return err
	}
	if state != newPublication {
		if err = observation.save(store); err != nil {
			return err
		}
	}
	if state == included {
		_, err = fmt.Fprintln(os.Stdout, tx.Hash())
		return err
	}
	next, err := prepareTransaction(ctx, client, key, chain, to, url, id, index, tx, state, &observation)
	if err != nil {
		return err
	}
	if tx == nil || tx.Hash() != next.Hash() {
		if err = saveTransaction(store, task, next, &observation); err != nil {
			return err
		}
	}
	tx = next
	return submit(ctx, client, tx, id, index, store, &observation)
}

func submit(ctx context.Context, client *ethclient.Client, tx *types.Transaction, id common.Hash, index uint32, store ethdb.KeyValueStore, observation *publicationObservation) error {
	if observation.FirstBroadcastAttempt == nil {
		observation.FirstBroadcastAttempt = &broadcastObservation{tx.Hash(), time.Now().UTC()}
		if err := observation.save(store); err != nil {
			return err
		}
	}
	if err := client.SendTransaction(ctx, tx); err != nil {
		if _, _, lookup := client.TransactionByHash(ctx, tx.Hash()); lookup != nil {
			return err
		}
	}
	if observation.FirstBroadcastObserved == nil {
		observation.FirstBroadcastObserved = &broadcastObservation{tx.Hash(), time.Now().UTC()}
		if err := observation.save(store); err != nil {
			return err
		}
	}
	receipt, err := bind.WaitMined(ctx, client, tx.Hash())
	if err != nil {
		return err
	}
	ok, err := registeredReceipt(ctx, client, receipt, tx, id, index)
	if err != nil {
		return err
	}
	if receipt.Status != types.ReceiptStatusSuccessful || !ok {
		return errors.New("transaction did not register the requested publication")
	}
	observation.reconcile(receipt)
	if err = observation.save(store); err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, tx.Hash())
	return err
}

func saveTransaction(store ethdb.KeyValueStore, task []byte, tx *types.Transaction, observation *publicationObservation) error {
	raw, err := tx.MarshalBinary()
	if err != nil {
		return err
	}
	batch := store.NewBatch()
	defer batch.Close()
	if err = observation.put(batch); err != nil {
		return err
	}
	if err = batch.Put(task, raw); err != nil {
		return err
	}
	if err = batch.Write(); err != nil {
		return err
	}
	return store.SyncKeyValue()
}

var registryABI = sync.OnceValues(func() (abi.ABI, error) {
	artifact, err := jsonfile.Read[struct{ ABI json.RawMessage }]("contracts/out/L1Settlement.sol/L1Settlement.json")
	if err != nil {
		return abi.ABI{}, err
	}
	return abi.JSON(bytes.NewReader(artifact.ABI))
})

func registeredReceipt(ctx context.Context, client *ethclient.Client, receipt *types.Receipt, tx *types.Transaction, id common.Hash, index uint32) (bool, error) {
	contract, err := registryABI()
	if err != nil {
		return false, err
	}
	event := contract.Events["DAPublished"]
	data, err := event.Inputs.NonIndexed().Pack(index, tx.BlobHashes())
	if err != nil {
		return false, err
	}
	query, err := contract.Pack("settlementInstance")
	if err != nil {
		return false, err
	}
	instance, err := client.CallContractAtHash(ctx, ethereum.CallMsg{To: tx.To(), Data: query}, receipt.BlockHash)
	if err != nil {
		return false, err
	}
	if len(instance) != common.HashLength {
		return false, nil
	}
	pub, err := publicationID(event, common.BytesToHash(instance), id, index, tx.BlobHashes())
	if err != nil {
		return false, err
	}
	for _, log := range receipt.Logs {
		if log.Address == *tx.To() && len(log.Topics) == 3 && log.Topics[0] == event.ID && log.Topics[1] == id && log.Topics[2] == pub && bytes.Equal(log.Data, data) {
			return true, nil
		}
	}
	return false, nil
}

func replacementCap(market, previous *big.Int) *big.Int {
	factor := new(big.Int).SetUint64(100 + blobpool.DefaultConfig.PriceBump)
	minimum := new(big.Int).Mul(previous, factor)
	minimum.Div(minimum, big.NewInt(100))
	if minimum.Cmp(market) > 0 {
		return minimum
	}
	return market
}

func prepareTransaction(ctx context.Context, client *ethclient.Client, key *ecdsa.PrivateKey, chain *big.Int, to common.Address, url string, id common.Hash, index uint32, prior *types.Transaction, state publicationState, observation *publicationObservation) (*types.Transaction, error) {
	if prior != nil {
		data, sidecar := prior.Data(), prior.BlobTxSidecar()
		if state == nonceConsumed {
			prior = nil
		}
		return signPublication(ctx, client, key, to, data, sidecar, chain, prior)
	}
	if url == "" {
		return nil, errors.New("new publication requires a Prepared URL")
	}
	code, err := client.CodeAt(ctx, to, nil)
	if err != nil {
		return nil, err
	}
	if len(code) == 0 {
		return nil, errors.New("settlement deployment unavailable")
	}
	sidecar, data, err := readPublication(ctx, url, id, index, observation)
	if err != nil {
		return nil, err
	}
	return signPublication(ctx, client, key, to, data, sidecar, chain, nil)
}

func publicationID(event abi.Event, instance, id common.Hash, index uint32, hashes []common.Hash) (common.Hash, error) {
	digest := abi.Argument{Type: event.Inputs[0].Type}
	args := append(abi.Arguments{digest, digest, digest}, event.Inputs.NonIndexed()...)
	raw, err := args.Pack(crypto.Keccak256Hash([]byte("METIS_PUBLICATION_V1")), instance, id, index, hashes)
	if err != nil {
		return common.Hash{}, err
	}
	return crypto.Keccak256Hash(raw), nil
}

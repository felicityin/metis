package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"

	"github.com/metisl2/metis/da"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/storage"
)

func TestPublicationVector(t *testing.T) {
	t.Chdir("../..")
	v, err := jsonfile.Read[struct {
		Instance, Batch, ID common.Hash
		Offset              uint32
		Hashes              []common.Hash
	}]("spec/testvectors/da/publication.json")
	if err != nil {
		t.Fatal(err)
	}
	source, err := jsonfile.Read[struct{ Manifest da.BatchManifest }]("spec/testvectors/da/maximum-record-openings.json")
	if err != nil {
		t.Fatal(err)
	}
	batch, err := source.Manifest.ID()
	if err != nil || batch != v.Batch || !reflect.DeepEqual(source.Manifest.BlobVersionedHashes[1:3], v.Hashes) || v.Offset != 1 {
		t.Fatalf("publication positions differ from the signed batch: %v", err)
	}
	registry, err := registryABI()
	if err != nil {
		t.Fatal(err)
	}
	id, err := publicationID(registry.Events["DAPublished"], v.Instance, v.Batch, v.Offset, v.Hashes)
	if err != nil || id != v.ID {
		t.Fatal("publication ABI", id, err)
	}
}

func TestReplacementCap(t *testing.T) {
	for _, tc := range []struct{ market, want int64 }{{3, 10}, {15, 15}} {
		if got := replacementCap(big.NewInt(tc.market), big.NewInt(5)); got.Int64() != tc.want {
			t.Fatalf("market %d: got %s, want %d", tc.market, got, tc.want)
		}
	}
}

func TestFetchBlobFromMirrors(t *testing.T) {
	root := "../../spec/testvectors/da/segment/"
	v, err := jsonfile.Read[struct{ Manifest da.BatchManifest }](root + "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(root + "blob.bin")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good" {
			_, _ = w.Write(raw)
			return
		}
		_, _ = w.Write(make([]byte, len(raw)))
	}))
	defer server.Close()
	args := []string{v.Manifest.BlobVersionedHashes[0].Hex(), server.URL + "/bad"}
	var dst bytes.Buffer
	if err := fetchBlob(t.Context(), args, &dst); !errors.Is(err, errInvalidMirrorBlob) || dst.Len() != 0 {
		t.Fatalf("corrupt mirror diagnosis: %v", err)
	}
	if err := fetchBlob(t.Context(), append(args, server.URL+"/good"), &dst); err != nil || !bytes.Equal(dst.Bytes(), raw) {
		t.Fatal("failed to recover authenticated Blob", err)
	}
}

type publisherRPC struct {
	reverted, revoked bool
	nonce             hexutil.Uint64
}

func (p publisherRPC) GetTransactionReceipt(_ common.Hash) (json.RawMessage, error) {
	if !p.reverted {
		return json.RawMessage("null"), nil
	}
	return json.Marshal(types.Receipt{Status: types.ReceiptStatusFailed, Logs: []*types.Log{}, BlockNumber: big.NewInt(10)})
}
func (p publisherRPC) GetTransactionCount(common.Address, string) hexutil.Uint64 { return p.nonce }
func (publisherRPC) MaxPriorityFeePerGas() hexutil.Uint64                        { return 1 }
func (publisherRPC) BlobBaseFee() hexutil.Uint64                                 { return 1 }
func (publisherRPC) GetBlockByNumber(string, bool) *types.Header {
	return &types.Header{Number: big.NewInt(10), Difficulty: new(big.Int), BaseFee: big.NewInt(1)}
}
func (p publisherRPC) EstimateGas(map[string]json.RawMessage) (hexutil.Uint64, error) {
	if p.revoked {
		return 0, errors.New("publisher authorization revoked")
	}
	return 50000, nil
}

func TestRepublishFromJournal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream publisherRPC
		state    publicationState
	}{
		{"competing transaction", publisherRPC{nonce: 2}, nonceConsumed},
		{"reverted publication", publisherRPC{nonce: 2, reverted: true}, nonceConsumed},
		{"rebroadcast", publisherRPC{nonce: 1}, retrySigned},
		{"authorization revoked", publisherRPC{nonce: 1, revoked: true}, retrySigned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			server := rpc.NewServer()
			defer server.Stop()
			if err := server.RegisterName("eth", tc.upstream); err != nil {
				t.Fatal(err)
			}
			client := ethclient.NewClient(rpc.DialInProc(server))
			defer client.Close()
			key, err := crypto.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			chain := big.NewInt(777)
			to := common.Address{1}
			sidecar := types.NewBlobTxSidecar(types.BlobSidecarVersion0, []kzg4844.Blob{{1: 42}}, []kzg4844.Commitment{{1}}, []kzg4844.Proof{{2}})
			signed, err := types.SignNewTx(key, types.LatestSignerForChainID(chain), &types.BlobTx{
				ChainID: uint256.MustFromBig(chain), Nonce: 1, GasTipCap: uint256.NewInt(1), GasFeeCap: uint256.NewInt(2), Gas: 60000, To: to, Value: new(uint256.Int), Data: []byte{3, 2, 1}, BlobFeeCap: uint256.NewInt(2), BlobHashes: sidecar.BlobHashes(), Sidecar: sidecar,
			})
			if err != nil {
				t.Fatal(err)
			}
			store, err := storage.OpenSignerJournal(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = store.Close() }()
			task := []byte("publication")
			var observation publicationObservation
			if err := saveTransaction(store, task, signed, &observation); err != nil {
				t.Fatal(err)
			}
			sender := crypto.PubkeyToAddress(key.PublicKey)
			prior, state, err := pending(ctx, store, task, client, sender, common.Hash{}, 0, &observation)
			if err != nil || state != tc.state {
				t.Fatalf("journal reconciliation: state %d, error %v", state, err)
			}
			next, err := prepareTransaction(ctx, client, key, chain, to, "", common.Hash{}, 0, prior, state, &observation)
			if tc.upstream.revoked {
				if err == nil || !strings.Contains(err.Error(), "publisher authorization revoked") {
					t.Fatalf("expected revocation on retry, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if state == retrySigned && next.Hash() != signed.Hash() {
				t.Fatal("rebroadcast changed signed transaction")
			}
			if next.Nonce() != uint64(tc.upstream.nonce) || !bytes.Equal(next.Data(), signed.Data()) || !reflect.DeepEqual(next.BlobTxSidecar(), sidecar) {
				t.Fatal("republish changed frozen data or reused a consumed nonce")
			}
		})
	}
}

func TestPublicationStatusRetainsReorgObservations(t *testing.T) {
	id, genesis := common.Hash{1}, common.Hash{2}
	to, sender := common.Address{1}, common.Address{2}
	dir := t.TempDir()
	db, err := storage.OpenSignerJournal(filepath.Join(dir, genesis.Hex(), to.Hex(), sender.Hex()))
	if err != nil {
		t.Fatal(err)
	}
	o := publicationObservation{BatchID: id, BatchBlobCount: 3, Index: 2, Publisher: sender, PreparedAt: time.Now().UTC()}
	first := types.Receipt{TxHash: common.Hash{3}, BlockHash: common.Hash{4}, BlockNumber: big.NewInt(7)}
	o.reconcile(&first)
	includedAt := o.Included.ObservedAt
	o.reconcile(&first)
	if !o.Included.ObservedAt.Equal(includedAt) || len(o.PastInclusions) != 0 {
		t.Fatal("unchanged receipt reset inclusion timing")
	}
	o.reconcile(nil)
	if o.Included != nil || len(o.PastInclusions) != 1 || o.PastInclusions[0].NoLongerObservedAt == nil {
		t.Fatal("old inclusion still current")
	}
	next := types.Receipt{TxHash: first.TxHash, BlockHash: common.Hash{5}, BlockNumber: big.NewInt(8), TransactionIndex: 2}
	o.reconcile(&next)
	if err = o.save(db); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := publicationStatusCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{id.Hex(), "--network", genesis.Hex(), "--contract", to.Hex(), "--journal", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got publicationObservation
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, o) {
		t.Fatalf("audit output differs from journal: %s", out.Bytes())
	}
}

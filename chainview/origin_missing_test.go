package chainview

import (
	"errors"
	"io"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	elstate "github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/ethereum/go-ethereum/triedb"
	"github.com/ethereum/go-ethereum/triedb/database"
	"github.com/holiman/uint256"

	"github.com/metisl2/metis/execution"
	"github.com/metisl2/metis/genesis"
)

// A partly pruned execution state, whose storage trie of L1Origin is gone,
// fails the L1Origin proof with a missing trie node. ReplayParent reports it as
// missing history of the height; an intact state still proves.
func TestOriginNodesPrunedStorageIsMissingHistory(t *testing.T) {
	t.Parallel()
	mem := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(mem, triedb.HashDefaults)
	db := elstate.NewDatabase(tdb, elstate.NewCodeDB(mem))
	st, err := elstate.New(types.EmptyRootHash, db)
	if err != nil {
		t.Fatal(err)
	}
	origin := genesis.OriginAddress()
	st.SetNonce(origin, 1, 0)
	st.SetBalance(origin, uint256.NewInt(1), 0)
	for i := range 6 {
		st.SetState(origin, common.BigToHash(big.NewInt(int64(i))), common.BigToHash(big.NewInt(int64(i+7))))
	}
	root, err := st.Commit(params.Rules{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := tdb.Commit(root, false); err != nil {
		t.Fatal(err)
	}
	intact, err := elstate.New(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := originNodes(t.Context(), intact, root); err != nil {
		t.Fatalf("intact state: %v", err)
	}

	storage := st.GetStorageRoot(origin)
	if err := mem.Delete(storage[:]); err != nil {
		t.Fatal(err)
	}
	pruned, err := elstate.New(root, db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = originNodes(t.Context(), pruned, root)
	if err == nil {
		t.Fatal("pruned storage proves its L1Origin")
	}
	var missing *execution.MissingHistory
	if got := originMissing(err, 3); !errors.As(got, &missing) || missing.Kind != "execution state" || missing.Height != 3 {
		t.Fatalf("pruned storage: %v", got)
	}
	// Any other error is returned as is.
	other := errors.New("decode failed")
	if got := originMissing(other, 3); !errors.Is(got, other) || errors.As(got, &missing) {
		t.Fatalf("other error: %v", got)
	}
}

// nodeStore is a trie node store that answers every read with one result.
type nodeStore struct {
	open error
	read error
}

func (s nodeStore) NodeReader(common.Hash) (database.NodeReader, error) { return s, s.open }

func (s nodeStore) Node(common.Hash, []byte, common.Hash) ([]byte, error) { return nil, s.read }

// geth's trie reader reports an absent node and a failed read of one with the
// same error type. Only the absent node is missing history: a storage fault
// keeps its cause, so that a client does not take it for pruning.
func TestOriginMissingKeepsStorageFaults(t *testing.T) {
	t.Parallel()
	origin := genesis.OriginAddress()
	open := func(store nodeStore) error {
		id := trie.StorageTrieID(common.Hash{1}, crypto.Keccak256Hash(origin[:]), common.Hash{2})
		_, err := trie.NewStateTrie(id, store)
		if _, ok := errors.AsType[*trie.MissingNodeError](err); !ok {
			t.Fatalf("the storage trie opened with %v", err)
		}

		return err
	}

	for name, store := range map[string]nodeStore{
		"absent node":       {},
		"unavailable state": {open: database.ErrStateUnavailable},
	} {
		var missing *execution.MissingHistory
		if got := originMissing(open(store), 3); !errors.As(got, &missing) || missing.Kind != "execution state" || missing.Height != 3 {
			t.Fatalf("%s: %v", name, got)
		}
	}

	for name, store := range map[string]nodeStore{
		"failed read": {read: io.ErrUnexpectedEOF},
		"failed open": {open: io.ErrUnexpectedEOF},
	} {
		var missing *execution.MissingHistory
		if got := originMissing(open(store), 3); !errors.Is(got, io.ErrUnexpectedEOF) || errors.As(got, &missing) {
			t.Fatalf("%s: %v", name, got)
		}
	}
}

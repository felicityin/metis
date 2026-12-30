package chainview

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	elstate "github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/triedb"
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

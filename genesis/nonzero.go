package genesis

import (
	"encoding/json"
	"errors"

	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/triedb"
	"github.com/holiman/uint256"
)

// geth's Genesis.Commit assumes height zero. At a nonzero origin, persist the
// allocation directly and publish only the new chain's genesis header at G.
func commitExecutionGenesis(g *core.Genesis, db ethdb.Database, td *triedb.Database) (*types.Block, error) {
	if g.Number == 0 {
		return g.Commit(db, td, nil)
	}
	if err := g.Config.CheckConfigForkOrder(); err != nil {
		return nil, err
	}
	st, err := state.New(types.EmptyRootHash, state.NewDatabase(td, state.NewCodeDB(db)))
	if err != nil {
		return nil, err
	}
	for addr, acct := range g.Alloc {
		if acct.Balance != nil {
			st.AddBalance(addr, uint256.MustFromBig(acct.Balance), tracing.BalanceIncreaseGenesisBalance)
		}
		st.SetCode(addr, acct.Code, tracing.CodeChangeGenesis)
		st.SetNonce(addr, acct.Nonce, tracing.NonceChangeGenesis)
		for key, value := range acct.Storage {
			st.SetState(addr, key, value)
		}
	}
	root, err := st.Commit(params.Rules{}, g.Number)
	if err != nil {
		return nil, err
	}
	if root != types.EmptyRootHash {
		if err := td.Commit(root, false); err != nil {
			return nil, err
		}
	}
	b := g.ToBlock()
	if root != b.Root() {
		return nil, errors.New("nonzero genesis allocation root differs from geth")
	}
	alloc, err := json.Marshal(g.Alloc)
	if err != nil {
		return nil, err
	}
	return b, writeExecutionOrigin(db, b, g.Config, alloc)
}
func writeExecutionOrigin(db ethdb.Database, b *types.Block, config *params.ChainConfig, alloc []byte) error {
	batch := db.NewBatch()
	defer batch.Close()
	hash := b.Hash()
	if alloc != nil {
		rawdb.WriteGenesisStateSpec(batch, hash, alloc)
	}
	rawdb.WriteBlock(batch, b)
	rawdb.WriteReceipts(batch, hash, b.NumberU64(), nil)
	rawdb.WriteCanonicalHash(batch, hash, b.NumberU64())
	rawdb.WriteHeadBlockHash(batch, hash)
	rawdb.WriteHeadFastBlockHash(batch, hash)
	rawdb.WriteHeadHeaderHash(batch, hash)
	rawdb.WriteChainConfig(batch, hash, config)
	return batch.Write()
}

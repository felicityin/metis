package execution

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/ethereum/go-ethereum/triedb/database"
)

// intervalDatabase resolves unchanged nodes against one retained parent, even
// after committing the interval's start root. Only the request owns its writes.
type intervalDatabase struct {
	state.Database
	ctx    context.Context
	parent database.NodeReader
	code   state.ContractCodeReader
	nodes  map[common.Hash][]byte
	codes  map[common.Hash][]byte
}

// OpenIntervalState creates a request-owned execution state over a retained root.
func OpenIntervalState(ctx context.Context, root common.Hash, source *state.StateDB) (*state.StateDB, error) {
	db := source.Database()
	parent, err := (pathNodeSource{db.TrieDB(), ctx}).NodeReader(root)
	if err != nil {
		return nil, err
	}
	return state.New(root, &intervalDatabase{
		Database: db, ctx: ctx, parent: parent, code: source.Reader(),
		nodes: make(map[common.Hash][]byte), codes: make(map[common.Hash][]byte),
	})
}

func (db *intervalDatabase) NodeReader(common.Hash) (database.NodeReader, error) {
	return db, nil
}

func (db *intervalDatabase) Node(owner common.Hash, path []byte, hash common.Hash) ([]byte, error) {
	if err := context.Cause(db.ctx); err != nil {
		return nil, err
	}
	if blob, ok := db.nodes[hash]; ok {
		return blob, nil
	}
	return db.parent.Node(owner, path, hash)
}

func (db *intervalDatabase) OpenTrie(root common.Hash) (state.Trie, error) {
	return trie.NewStateTrie(trie.StateTrieID(root), db)
}

func (db *intervalDatabase) OpenStorageTrie(root common.Hash, addr common.Address, storageRoot common.Hash, _ state.Trie) (state.Trie, error) {
	return trie.NewStateTrie(trie.StorageTrieID(root, crypto.Keccak256Hash(addr[:]), storageRoot), db)
}

func (db *intervalDatabase) Reader(root common.Hash) (state.Reader, error) {
	return intervalReader{db, root}, nil
}

func (db *intervalDatabase) Commit(update *state.StateUpdate) error {
	if err := context.Cause(db.ctx); err != nil {
		return err
	}
	if update.Nodes != nil {
		for _, set := range update.Nodes.Sets {
			for _, node := range set.Nodes {
				if !node.IsDeleted() {
					db.nodes[node.Hash] = node.Blob
				}
			}
		}
	}
	for _, code := range update.Codes {
		db.codes[code.Hash] = code.Blob
	}
	return nil
}

type intervalReader struct {
	db   *intervalDatabase
	root common.Hash
}

func (r intervalReader) Account(addr common.Address) (*types.StateAccount, error) {
	accounts, err := r.db.OpenTrie(r.root)
	if err != nil {
		return nil, err
	}
	return accounts.GetAccount(addr)
}

func (r intervalReader) Storage(addr common.Address, key common.Hash) (common.Hash, error) {
	account, err := r.Account(addr)
	if err != nil || account == nil || account.Root == types.EmptyRootHash {
		return common.Hash{}, err
	}
	storage, err := r.db.OpenStorageTrie(r.root, addr, account.Root, nil)
	if err != nil {
		return common.Hash{}, err
	}
	value, err := storage.GetStorage(addr, key[:])
	return common.BytesToHash(value), err
}

func (r intervalReader) Code(addr common.Address, hash common.Hash) []byte {
	if code, ok := r.db.codes[hash]; ok {
		return code
	}
	return r.db.code.Code(addr, hash)
}

func (r intervalReader) Has(addr common.Address, hash common.Hash) bool {
	_, ok := r.db.codes[hash]
	return ok || r.db.code.Has(addr, hash)
}

func (r intervalReader) CodeSize(addr common.Address, hash common.Hash) int {
	if code, ok := r.db.codes[hash]; ok {
		return len(code)
	}
	return r.db.code.CodeSize(addr, hash)
}

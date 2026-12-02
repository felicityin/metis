package genesis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/ethdb/pebble"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/holiman/uint256"
	"github.com/metis-devops/metis-l2state/statefile"
)

// MigrationBaseline identifies the approved migrate output and its historical source.
// ChainID is established separately by the source network configuration.
type MigrationBaseline struct {
	SourceGenesis, SourceBlockHash, LegacySourceRoot, L2StateFinalRoot common.Hash
	SourceHeight                                                       uint64
}

// ImportMigrationBaseline publishes a standalone offline database after complete stream verification.
func ImportMigrationBaseline(ctx context.Context, src io.Reader, expected MigrationBaseline, scheme, destination string) error {
	if scheme != rawdb.HashScheme && scheme != rawdb.PathScheme {
		return errors.New("unsupported migration state scheme")
	}
	if _, err := os.Lstat(destination); err == nil {
		return errors.New("migration database already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	reader, err := statefile.NewReader(ctx, src)
	if err != nil {
		return err
	}
	defer reader.Close()
	h := reader.Header()
	if h.Metadata.IndexVersion != 1 || h.Metadata.Genesis != expected.SourceGenesis || h.Header.Hash() != expected.SourceBlockHash || !h.Header.Number.IsUint64() || h.Header.Number.Uint64() != expected.SourceHeight || h.Header.Root != expected.LegacySourceRoot {
		return errors.New("migration stream differs from approved source")
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".l2state-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	db, err := pebble.New(dir, 16, 16, "", false)
	if err != nil {
		return err
	}
	err = writeMigrationTrie(reader, expected.L2StateFinalRoot, scheme, db)
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	return os.Rename(dir, destination)
}

func writeMigrationTrie(reader *statefile.Reader, expected common.Hash, scheme string, db ethdb.KeyValueStore) error {
	batch := db.NewBatch()
	defer batch.Close()
	stack := func(owner common.Hash) *trie.StackTrie {
		return trie.NewStackTrie(func(path []byte, hash common.Hash, blob []byte) {
			rawdb.WriteTrieNode(batch, owner, path, hash, blob, scheme)
		})
	}
	accounts := stack(common.Hash{})
	var slots *trie.StackTrie
	var owner common.Hash
	var account types.StateAccount
	for {
		rec, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		switch rec.Kind {
		case statefile.AccountStart:
			a := rec.Account
			owner = crypto.Keccak256Hash(a.Address[:])
			slots = stack(owner)
			account = types.StateAccount{Nonce: a.Nonce, Balance: uint256.MustFromBig(a.Balance), CodeHash: a.CodeHash[:]}
		case statefile.StorageEntry:
			err = storeMigrationSlot(batch, scheme, slots, owner, common.Hash(rec.Storage.Key), rec.Storage.Value)
		case statefile.AccountEnd:
			err = storeMigrationAccount(batch, scheme, accounts, owner, account, slots.Hash(), rec.StorageRoot)
		case statefile.CodeEntry:
			rawdb.WriteCode(batch, rec.CodeHash, rec.Code)
		}
		if err != nil {
			return err
		}
		if batch.ValueSize() >= ethdb.IdealBatchSize {
			if err := batch.Write(); err != nil {
				return err
			}
			batch.Reset()
		}
	}
	summary, err := reader.Result()
	if err != nil {
		return err
	}
	root := accounts.Hash()
	if root != summary.FinalStateRoot || root != expected {
		return fmt.Errorf("reconstructed migration root %s differs from approved baseline", root)
	}
	if scheme == rawdb.PathScheme {
		rawdb.WriteSnapshotRoot(batch, root)
	}
	if err := batch.Write(); err != nil {
		return err
	}
	return db.SyncKeyValue()
}

func storeMigrationAccount(batch ethdb.Batch, scheme string, accounts *trie.StackTrie, owner common.Hash, account types.StateAccount, root, expected common.Hash) error {
	account.Root = root
	if account.Root != expected {
		return errors.New("reconstructed migration storage root differs")
	}
	value, err := rlp.EncodeToBytes(&account)
	if err != nil {
		return err
	}
	if err := accounts.Update(owner[:], value); err != nil {
		return err
	}
	if scheme == rawdb.PathScheme {
		rawdb.WriteAccountSnapshot(batch, owner, types.SlimAccountRLP(account))
	}
	return nil
}

func storeMigrationSlot(batch ethdb.Batch, scheme string, slots *trie.StackTrie, owner, key, word common.Hash) error {
	value, err := rlp.EncodeToBytes(common.TrimLeftZeroes(word[:]))
	if err != nil {
		return err
	}
	if err = slots.Update(key[:], value); err != nil {
		return err
	}
	if scheme == rawdb.PathScheme {
		rawdb.WriteStorageSnapshot(batch, owner, key, value)
	}
	return nil
}

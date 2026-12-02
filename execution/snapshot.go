// Package execution verifies and installs the execution state of a common checkpoint.
package execution

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/ethereum/go-ethereum/triedb"
)

// SnapshotSlot carries the secure trie key and canonical RLP storage value.
type SnapshotSlot struct {
	Key   common.Hash
	Value []byte
}
type SnapshotAccount struct {
	Key     common.Hash
	Account types.StateAccount
	Slots   []SnapshotSlot
	Code    []byte
}

// ExportState traverses only leaves reachable from the selected execution root.
func ExportState(db ethdb.Database, nodes *triedb.Database, root common.Hash) ([]SnapshotAccount, error) {
	leaves := func(id *trie.ID) (*trie.Iterator, error) {
		tree, err := trie.New(id, pathNodeSource{nodes, context.Background()})
		if err != nil {
			return nil, err
		}
		it, err := tree.NodeIterator(nil)
		if err != nil {
			return nil, err
		}
		return trie.NewIterator(it), nil
	}
	accounts, err := leaves(trie.StateTrieID(root))
	if err != nil {
		return nil, err
	}
	var rows []SnapshotAccount
	for accounts.Next() {
		row := SnapshotAccount{Key: common.BytesToHash(accounts.Key)}
		if err := rlp.DecodeBytes(accounts.Value, &row.Account); err != nil {
			return nil, err
		}
		slots, err := leaves(trie.StorageTrieID(root, row.Key, row.Account.Root))
		if err != nil {
			return nil, err
		}
		for slots.Next() {
			row.Slots = append(row.Slots, SnapshotSlot{common.BytesToHash(slots.Key), bytes.Clone(slots.Value)})
		}
		if slots.Err != nil {
			return nil, slots.Err
		}
		if !bytes.Equal(row.Account.CodeHash, types.EmptyCodeHash[:]) {
			row.Code = rawdb.ReadCode(db, common.BytesToHash(row.Account.CodeHash))
			if !bytes.Equal(crypto.Keccak256(row.Code), row.Account.CodeHash) {
				return nil, errors.New("missing snapshot account code")
			}
		}
		rows = append(rows, row)
	}
	return rows, accounts.Err
}

// InstallPathState writes a verified snapshot into the private Path store.
func InstallPathState(db, code ethdb.KeyValueStore, td *triedb.Database, root common.Hash, rows []SnapshotAccount) error {
	if err := td.Disable(); err != nil {
		return err
	}
	// Only the private installation store is passed here. Remove the
	// Genesis paths and flat leaves before adopting the new state.
	wipe := db.NewBatch()
	defer wipe.Close()
	iter := db.NewIterator(nil, nil)
	for iter.Next() {
		if err := wipe.Delete(iter.Key()); err != nil {
			iter.Release()
			return err
		}
	}
	err := iter.Error()
	iter.Release()
	if err != nil {
		return err
	}
	if err := wipe.Write(); err != nil {
		return err
	}
	if err := installSnapshotState(db, code, root, rows); err != nil {
		return err
	}
	if err := td.AdoptSyncedState(root); err != nil {
		return err
	}
	return db.SyncKeyValue()
}

func installSnapshotState(db, code ethdb.KeyValueStore, root common.Hash, rows []SnapshotAccount) error {
	batch := db.NewBatch()
	defer batch.Close()
	codes := code.NewBatch()
	defer codes.Close()
	accounts := trie.NewStackTrie(func(path []byte, _ common.Hash, blob []byte) {
		rawdb.WriteAccountTrieNode(batch, path, blob)
	})
	for _, row := range rows {
		if row.Account.Balance == nil || !bytes.Equal(crypto.Keccak256(row.Code), row.Account.CodeHash) {
			return fmt.Errorf("invalid snapshot account or code at %s", row.Key)
		}
		if err := writeSnapshotStorage(batch, row); err != nil {
			return err
		}
		if len(row.Code) > 0 {
			rawdb.WriteCode(codes, common.BytesToHash(row.Account.CodeHash), row.Code)
		}
		raw, err := rlp.EncodeToBytes(&row.Account)
		if err != nil {
			return err
		}
		if err = accounts.Update(row.Key[:], raw); err != nil {
			return err
		}
		rawdb.WriteAccountSnapshot(batch, row.Key, types.SlimAccountRLP(row.Account))
	}
	if accounts.Hash() != root {
		return errors.New("snapshot execution root mismatch")
	}
	if err := codes.Write(); err != nil {
		return err
	}
	if err := code.SyncKeyValue(); err != nil {
		return err
	}
	if err := batch.Write(); err != nil {
		return err
	}
	return db.SyncKeyValue()
}

func writeSnapshotStorage(batch ethdb.Batch, row SnapshotAccount) error {
	slots := trie.NewStackTrie(func(path []byte, _ common.Hash, blob []byte) {
		rawdb.WriteStorageTrieNode(batch, row.Key, path, blob)
	})
	for _, slot := range row.Slots {
		if err := slots.Update(slot.Key[:], slot.Value); err != nil {
			return err
		}
		rawdb.WriteStorageSnapshot(batch, row.Key, slot.Key, slot.Value)
	}
	if slots.Hash() != row.Account.Root {
		return fmt.Errorf("snapshot storage root mismatch at %s", row.Key)
	}
	return nil
}

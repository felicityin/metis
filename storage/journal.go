package storage

import (
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/ethdb/pebble"
)

func OpenSignerJournal(dir string) (ethdb.KeyValueStore, error) {
	return pebble.New(dir, 16, 16, "", false)
}

func readOptional(db ethdb.KeyValueReader, key []byte) ([]byte, error) {
	ok, err := db.Has(key)
	if err != nil || !ok {
		return nil, err
	}
	return db.Get(key)
}

func putSynced(db ethdb.KeyValueStore, key, value []byte) error {
	if err := db.Put(key, value); err != nil {
		return err
	}
	return db.SyncKeyValue()
}

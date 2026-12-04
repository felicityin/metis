package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/ethdb/pebble"
	"github.com/ethereum/go-ethereum/triedb"
	"github.com/ethereum/go-ethereum/triedb/pathdb"
)

const InitialStateDirectory = "state"

// ObserverLockFile serializes standalone node startup and offline snapshot import.
const ObserverLockFile = ".observer.lock"

// PathDB needs only the state freezer directory. Metis owns block history and
// does not start Geth's chain freezer, which assumes a contiguous zero-based chain.
type stateAncients struct {
	ethdb.Database
	dir string
}

func (db stateAncients) AncientDatadir() (string, error) { return db.dir, nil }

func OpenPathState(dir string, readOnly bool) (ethdb.Database, *triedb.Database, error) {
	kv, err := pebble.New(filepath.Join(dir, "kv"), 16, 16, "", readOnly)
	if err != nil {
		return nil, nil, err
	}
	db := stateAncients{rawdb.NewDatabase(kv), filepath.Join(dir, "ancient")}
	// Geth treats a freezer open failure as fatal. Create the freezer files
	// for a fresh directory through its error-returning constructors first.
	if !readOnly && rawdb.ReadSnapshotRoot(db) == (common.Hash{}) {
		for _, open := range []func(string, bool) (ethdb.ResettableAncientStore, error){rawdb.NewStateFreezer, rawdb.NewTrienodeFreezer} {
			freezer, err := open(db.dir, false)
			if err != nil {
				return nil, nil, errors.Join(err, db.Close())
			}
			if err := freezer.Close(); err != nil {
				return nil, nil, errors.Join(err, db.Close())
			}
		}
	}
	conf := *pathdb.Defaults
	conf.StateHistory = 0
	conf.TrienodeHistory = 0
	conf.EnableStateIndexing = !readOnly
	conf.NoHistoryIndexDelay = true
	conf.NoAsyncFlush = true
	conf.ReadOnly = readOnly
	td := triedb.NewDatabase(db, &triedb.Config{PathDB: &conf})
	return db, td, nil
}

func ClosePathState(db ethdb.Database, trie *triedb.Database) error {
	return errors.Join(trie.Close(), db.Close())
}

// Geth reports zero pending entries just before closing its initializer. Wait
// for its reader gate as well, so the first durable commit indexes synchronously.
func WaitPathHistory(ctx context.Context, td *triedb.Database) error {
	indexing := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "haven't been fully indexed yet")
	}
	lastState, lastTrie := ^uint64(0), ^uint64(0)
	stalled := time.Now()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		_, stateErr := td.HistoricStateReader(common.Hash{})
		_, trieErr := td.HistoricNodeReader(common.Hash{})
		if !indexing(stateErr) && !indexing(trieErr) {
			return nil
		}
		pendingState, pendingTrie, err := td.IndexProgress()
		if err != nil {
			return err
		}
		if pendingState != lastState || pendingTrie != lastTrie {
			stalled = time.Now()
			lastState, lastTrie = pendingState, pendingTrie
		}
		if time.Since(stalled) > 45*time.Second {
			return fmt.Errorf("path history indexing stalled with %d state and %d trie layers pending", pendingState, pendingTrie)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-tick.C:
		}
	}
}

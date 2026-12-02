package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/core/rawdb"
)

func TestOpenPathStateReturnsFreezerCreationError(t *testing.T) {
	for _, name := range []string{rawdb.MerkleStateFreezerName, rawdb.MerkleTrienodeFreezerName} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ancient := filepath.Join(dir, "ancient")
			if err := os.Mkdir(ancient, 0700); err != nil {
				t.Fatal(err)
			}
			blocked := filepath.Join(ancient, name)
			if err := os.WriteFile(blocked, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if db, trie, err := OpenPathState(dir, false); err == nil {
				_ = ClosePathState(db, trie)
				t.Fatal("opened a Path store with an obstructed freezer")
			}
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			db, trie, err := OpenPathState(dir, false)
			if err != nil {
				t.Fatal("could not retry after the freezer error", err)
			}
			if err := ClosePathState(db, trie); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWaitPathHistoryHonorsCancellation(t *testing.T) {
	db, trie, err := OpenPathState(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := ClosePathState(db, trie); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("history request ended")
	cancel(cause)
	if err := WaitPathHistory(ctx, trie); !errors.Is(err, cause) {
		t.Fatalf("history wait returned %v, want %v", err, cause)
	}
}

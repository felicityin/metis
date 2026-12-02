package node

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotInterruptedJournalWrite(t *testing.T) {
	dir := t.TempDir()
	pending := filepath.Join(dir, snapshotInstallDir)
	if err := os.Mkdir(pending, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pending, "job.tmp"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ResumeSnapshot(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete staging directory survived startup: %v", err)
	}
}

package testarchive

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedFiles(t *testing.T) {
	const archive = "../../spec/testvectors/normal-history.tar.gz"
	dir := t.TempDir()
	Extract(t, archive, dir, "1.ssz")
	got, err := os.ReadFile(filepath.Join(dir, "1.ssz"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../spec/testvectors/normal.ssz")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("first record differs from normal.ssz")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected extracted files: %v (%v)", entries, err)
	}
	if err := extract(archive, dir, "1.ssz", "missing.ssz"); err == nil || !strings.Contains(err.Error(), "missing.ssz") {
		t.Fatalf("expected missing entry error, got %v", err)
	}
}

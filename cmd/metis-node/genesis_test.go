package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/ethdb/pebble"

	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
)

func TestWrongExpectedIdentityLeavesDatadirEmpty(t *testing.T) {
	dir := t.TempDir()
	network := t.TempDir()
	if err := os.CopyFS(network, os.DirFS("../../spec/genesis")); err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(network, "commitments.json")
	if err := os.WriteFile(expected, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := nodeCommand()
	cmd.SetArgs([]string{"genesis", "init", "--network", network, "--artifacts", "../../contracts/out", "--datadir", dir})
	err := cmd.Execute()
	if err == nil || err.Error() != "expected genesis commitments differ" {
		t.Fatalf("unexpected validation: %v", err)
	}
	if _, err = os.Stat(filepath.Join(dir, "genesis")); !os.IsNotExist(err) {
		t.Fatal("unapproved genesis installed")
	}
}

func TestDatadirRequiredBeforeGenesisReads(t *testing.T) {
	for _, op := range []string{"init", "verify"} {
		cmd := nodeCommand()
		cmd.SetArgs([]string{"genesis", op, "--network", "missing"})
		if err := cmd.Execute(); err == nil || err.Error() != "--datadir is required" {
			t.Fatalf("%s: %v", op, err)
		}
	}
}

func TestImportMigrationBaselineCommand(t *testing.T) {
	fixture := "../../spec/testvectors/migration"
	out := filepath.Join(t.TempDir(), "baseline")
	cmd := nodeCommand()
	cmd.SetArgs([]string{"genesis", "import-migration-baseline", "--source-ref", filepath.Join(fixture, "source-ref.json"), "--state", filepath.Join(fixture, "baseline.l2state"), "--output", out})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	db, err := pebble.New(out, 16, 16, "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	ref, err := jsonfile.Read[genesis.MigrationBaseline](filepath.Join(fixture, "source-ref.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rawdb.ReadSnapshotRoot(db) != ref.L2StateFinalRoot {
		t.Fatal("published path database has wrong baseline root")
	}
}

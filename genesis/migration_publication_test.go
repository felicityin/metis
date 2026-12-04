package genesis_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/testgenesis"
)

func TestMigrationPublication(t *testing.T) {
	approved, candidate := testgenesis.Migrated(t)
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	manifestPath := filepath.Join(candidate, "manifest.json")
	original := read(manifestPath)
	baselinePath := filepath.Join(candidate, "baseline.l2state")
	baseline := read(baselinePath)
	dst := filepath.Join(t.TempDir(), "published")
	for _, tc := range []struct {
		name, want string
		mutate     func(*genesis.FinalMigrationManifest)
		stream     []byte
	}{
		{name: "source genesis", mutate: func(m *genesis.FinalMigrationManifest) { m.SourceGenesis[0] ^= 1 }, want: "source.l2state: migration source identity differs"},
		{name: "frozen block", mutate: func(m *genesis.FinalMigrationManifest) { m.SourceBlockHash[0] ^= 1 }, want: "source.l2state: migration source identity differs"},
		{name: "frozen height", mutate: func(m *genesis.FinalMigrationManifest) { m.SourceHeight++ }, want: "invalid migration manifest identity"},
		{name: "historical root", mutate: func(m *genesis.FinalMigrationManifest) { m.LegacySourceRoot[0] ^= 1 }, want: "source.l2state: historical state root differs"},
		{name: "baseline final root", mutate: func(m *genesis.FinalMigrationManifest) { m.L2StateFinalRoot[0] ^= 1 }, want: "migration baseline root differs"},
		{name: "foreign baseline", stream: read("../spec/testvectors/migration/baseline.l2state"), want: "baseline.l2state: migration source identity differs"},
		{name: "ordinary dump at frozen block", stream: read(filepath.Join(candidate, "source.l2state")), want: "baseline.l2state: migration source identity differs"},
		{name: "fresh dump", stream: read("../spec/genesis/execution.l2state"), want: "baseline.l2state: migration source identity differs"},
		{name: "truncated baseline", stream: baseline[:len(baseline)-1], want: "EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, data, restore := baselinePath, tc.stream, baseline
			if tc.mutate != nil {
				m, err := genesis.ReadManifest(manifestPath)
				if err != nil {
					t.Fatal(err)
				}
				tc.mutate(m.Migration)
				data, err = json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				path, restore = manifestPath, original
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.WriteFile(path, restore, 0600); err != nil {
					t.Fatal(err)
				}
			})
			err := genesis.PublishMigration(candidate, dst, "../contracts/out")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("publication: %v, want %q", err, tc.want)
			}
			if _, err = os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("failed publication left destination: %v", err)
			}
		})
	}
	if err := genesis.PublishMigration(candidate, dst, "../contracts/out"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read(filepath.Join(dst, "baseline.l2state")), baseline) {
		t.Fatal("published baseline differs")
	}
	img, err := genesis.BuildApproved(dst, "../contracts/out")
	if err != nil {
		t.Fatal(err)
	}
	if img.Commitments != approved.Commitments {
		t.Fatal("published commitments differ")
	}
	dir := t.TempDir()
	if err := img.Install(dir); err != nil {
		t.Fatal(err)
	}
	if err := img.VerifyBase(dir); err != nil {
		t.Fatal(err)
	}
}

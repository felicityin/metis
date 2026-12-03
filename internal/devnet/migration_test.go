package devnet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/metisl2/metis/internal/telemetry"
	"github.com/metisl2/metis/internal/testgenesis"
)

func TestMigrationNodeStartup(t *testing.T) {
	t.Chdir("..")
	img, network := testgenesis.Migrated(t)
	const artifacts = "../contracts/out"
	dir := t.TempDir()
	start := func() error {
		return run(t.Context(), dir, network, 0, config{Artifacts: artifacts}, telemetry.Config{})
	}
	if err := start(); err == nil || !strings.Contains(err.Error(), "install verified migration Genesis offline") {
		t.Fatalf("uninstalled network: %v", err)
	}
	if err := img.Install(dir); err != nil {
		t.Fatal(err)
	}
	node, _, err := openNodeWithMaterials(t.Context(), dir, network, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	head := node.Head()
	if err := node.Close(); err != nil {
		t.Fatal(err)
	}
	if head.H != 0 || head.E != 41 {
		t.Fatalf("unexpected head %v", head)
	}
	if err := os.WriteFile(filepath.Join(network, "state-delta.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil || !strings.Contains(err.Error(), "migration delta receipt differs") {
		t.Fatalf("corrupted receipt at startup: %v", err)
	}
}

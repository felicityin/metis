package testgenesis

import (
	"os"
	"testing"

	"github.com/metisl2/metis/genesis"
)

func Approved(t testing.TB) *genesis.Image {
	t.Helper()
	sourceDir := os.Getenv("METIS_GENESIS_SOURCE_DIR")
	if sourceDir == "" {
		sourceDir = "../spec/genesis"
	}
	return ApprovedFrom(t, sourceDir)
}

func ApprovedFrom(t testing.TB, sourceDir string) *genesis.Image {
	t.Helper()
	i, err := genesis.BuildApproved(sourceDir, "../contracts/out")
	if err != nil {
		t.Fatal(err)
	}
	return i
}

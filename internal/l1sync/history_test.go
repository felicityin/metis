package l1sync

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source"
)

// The node exports the authority under Go's field names and serves those
// bytes; the Rust prover reads the same file. The fixture is that export.
func TestAuthorityExport(t *testing.T) {
	spec := filepath.Join("..", "..", "spec", "genesis")
	auth, err := jsonfile.Read[l1source.Authority](filepath.Join(spec, "authority.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(spec, "authority.export.json"))
	if err != nil {
		t.Fatal(err)
	}
	exported, err := json.Marshal(auth)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(exported, raw) {
		t.Fatalf("authority export differs:\n%s", exported)
	}
}

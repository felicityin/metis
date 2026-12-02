package devnet

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"

	"github.com/metisl2/metis/genesis"
)

// PrepareManifest assigns one instance to a development network directory.
func PrepareManifest(network, template string, chainID uint64) error {
	m, err := genesis.ReadManifest(template)
	if err != nil {
		return err
	}
	if chainID != 0 {
		m.ChainID = chainID
	}
	path := filepath.Join(network, "manifest.json")
	existing, err := genesis.ReadManifest(path)
	if err == nil {
		m.Instance = existing.Instance
		if !reflect.DeepEqual(m, existing) {
			return errors.New("development manifest differs from the selected recipe")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	rand.Read(m.Instance[:])
	if err := os.MkdirAll(network, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(network, ".manifest-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	out := json.NewEncoder(tmp)
	out.SetIndent("", "  ")
	if err := errors.Join(out.Encode(m), tmp.Close()); err != nil {
		return err
	}
	return os.Link(tmp.Name(), path)
}

package noderun

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	lpcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// EnsurePeerIdentity provisions an identity or returns the ID of the existing key.
func EnsurePeerIdentity(dir string) (peer.ID, error) {
	key, err := networkKey(dir, true)
	if err != nil {
		return "", err
	}
	return peer.IDFromPrivateKey(key)
}

const peerKeyFile = "peer.key"

func networkKey(dir string, create bool) (lpcrypto.PrivKey, error) {
	path := filepath.Join(dir, peerKeyFile)
	data, err := os.ReadFile(path) // #nosec G304 -- selected node directory
	if errors.Is(err, os.ErrNotExist) && create {
		k, _, err := lpcrypto.GenerateEd25519Key(rand.Reader)
		if err != nil {
			return nil, err
		}
		data, err = lpcrypto.MarshalPrivateKey(k)
		if err != nil {
			return nil, err
		}
		return k, os.WriteFile(path, data, 0600)
	}
	if err != nil {
		return nil, err
	}
	return lpcrypto.UnmarshalPrivateKey(data)
}

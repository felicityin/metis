// Package testsigner supplies in-memory operator keys for protocol fixtures.
package testsigner

import (
	"context"
	"crypto/ecdsa"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/signer"
)

type Key struct{ Private *ecdsa.PrivateKey }

func (k Key) Address() common.Address { return crypto.PubkeyToAddress(k.Private.PublicKey) }

func (k Key) SignDigest(ctx context.Context, d common.Hash) ([65]byte, error) {
	if err := ctx.Err(); err != nil {
		return [65]byte{}, err
	}
	sig, err := crypto.Sign(d[:], k.Private)
	if err != nil {
		return [65]byte{}, err
	}
	return [65]byte(sig), nil
}

func Open(dir string, key *ecdsa.PrivateKey, source signer.FinalizedSource) (*signer.Signer, error) {
	return signer.Open(dir, Key{key}, &key.PublicKey, source)
}

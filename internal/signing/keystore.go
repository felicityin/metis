package signing

import (
	"bytes"
	"context"
	"os"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
)

// Keystore signs with an account unlocked by the caller.
type Keystore struct {
	Store   *keystore.KeyStore
	Account accounts.Account
}

// Backend signs the digest computed by the owning protocol.
type Backend interface {
	SignDigest(context.Context, common.Hash) ([65]byte, error)
	Address() common.Address
}

// ReadPasswordFile strips line terminators while preserving spaces in the passphrase.
func ReadPasswordFile(path string) (string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- operator-configured password file.
	return string(bytes.TrimRight(data, "\r\n")), err
}

func OpenKeystore(dir, passwordFile string, address common.Address) (*Keystore, error) {
	store := keystore.NewKeyStore(dir, keystore.StandardScryptN, keystore.StandardScryptP)
	account, err := store.Find(accounts.Account{Address: address})
	if err != nil {
		return nil, err
	}
	password, err := ReadPasswordFile(passwordFile)
	if err != nil {
		return nil, err
	}
	if err := store.Unlock(account, password); err != nil {
		return nil, err
	}
	return &Keystore{Store: store, Account: account}, nil
}

func (k Keystore) Address() common.Address { return k.Account.Address }

func (k Keystore) Lock() error { return k.Store.Lock(k.Account.Address) }

func (k Keystore) SignDigest(ctx context.Context, digest common.Hash) ([65]byte, error) {
	if err := ctx.Err(); err != nil {
		return [65]byte{}, err
	}
	sig, err := k.Store.SignHash(k.Account, digest[:])
	if err != nil {
		return [65]byte{}, err
	}
	return [65]byte(sig), nil
}

func KeystoreID(address common.Address) string { return "keystore:" + address.Hex() }
func (k Keystore) KeyID() string               { return KeystoreID(k.Account.Address) }

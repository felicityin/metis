package genesis

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethdb/pebble"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/ethereum/go-ethereum/triedb"
	"github.com/ethereum/go-ethereum/triedb/pathdb"

	"github.com/metisl2/metis/internal/jsonfile"
)

func TestMigrationBaseline(t *testing.T) {
	const dir = "../spec/testvectors/migration"
	ref, err := jsonfile.Read[MigrationBaseline](filepath.Join(dir, "source-ref.json"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "baseline.l2state"))
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{rawdb.HashScheme, rawdb.PathScheme} {
		t.Run(scheme, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "baseline")
			wrongSource, wrongRoot := ref, ref
			wrongSource.SourceHeight++
			wrongRoot.L2StateFinalRoot = types.EmptyRootHash
			for _, tc := range []struct {
				name     string
				input    []byte
				expected MigrationBaseline
			}{
				{"source height", data, wrongSource}, {"baseline root", data, wrongRoot}, {"truncated footer", data[:len(data)-1], ref},
			} {
				if err := ImportMigrationBaseline(t.Context(), bytes.NewReader(tc.input), tc.expected, scheme, dest); err == nil {
					t.Fatalf("accepted %s", tc.name)
				}
				if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("published failed %s import", tc.name)
				}
			}
			if err := ImportMigrationBaseline(t.Context(), bytes.NewReader(data), ref, scheme, dest); err != nil {
				t.Fatal(err)
			}
			kv, err := pebble.New(dest, 16, 16, "", true)
			if err != nil {
				t.Fatal(err)
			}
			db := rawdb.NewDatabase(kv)
			defer func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			}()
			config := triedb.HashDefaults
			if scheme == rawdb.PathScheme {
				config = &triedb.Config{PathDB: pathdb.ReadOnly}
			}
			td := triedb.NewDatabase(db, config)
			defer func() {
				if err := td.Close(); err != nil {
					t.Error(err)
				}
			}()
			accounts, err := trie.New(trie.StateTrieID(ref.L2StateFinalRoot), td)
			if err != nil {
				t.Fatal(err)
			}
			address := common.HexToAddress("0x01")
			owner := crypto.Keccak256Hash(address[:])
			value, err := accounts.Get(owner[:])
			if err != nil {
				t.Fatal(err)
			}
			var account types.StateAccount
			if err := rlp.DecodeBytes(value, &account); err != nil {
				t.Fatal(err)
			}
			code := rawdb.ReadCode(db, common.BytesToHash(account.CodeHash))
			if account.Nonce != 3 || account.Balance.CmpUint64(9) != 0 || !bytes.Equal(code, []byte{0}) {
				t.Fatal("reopened migration account differs")
			}
			slots, err := trie.New(trie.StorageTrieID(ref.L2StateFinalRoot, owner, account.Root), td)
			if err != nil {
				t.Fatal(err)
			}
			key := common.HexToHash("0x23")
			value, err = slots.Get(key[:])
			if err != nil || !bytes.Equal(value, []byte{0x17}) {
				t.Fatalf("hashed slot: %x %v", value, err)
			}
		})
	}
}

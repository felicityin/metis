package devnet

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	lpcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/signing"
)

var (
	coreMembers   = []string{"relay-a", "relay-b", "validator", "sequencer-a", "sequencer-b"}
	publicMembers = slices.Concat(coreMembers, []string{"archive", "archive-b", "full"})
)

const (
	DevelopmentNetwork   = "spec/genesis"
	DevelopmentArtifacts = "contracts/out"
	RoleFull             = "full"
	RoleArchive          = "archive"
)

type NodeConfig struct {
	History                HistoryConfig
	ReplayWitnessBytes     uint64 `json:",omitempty"`
	Role, Listen, Announce string
	Seeds, Archives        []string
	AdminPort              int
	Network, Artifacts     string
}

type config struct {
	NodeConfig
	Public   bool
	Observer bool
	Gateways []string
	Index    uint64
}

// Standalone observers select their own Genesis source. Devnet orchestration
// supplies the source for the whole network and may rewrite member configs.
func readDevnetConfig(path string) (config, error) {
	cfg, err := jsonfile.Read[config](path)
	if err == nil && cfg.Network != "" {
		return config{}, fmt.Errorf("standalone node configuration in %s; use metis-node run --dir %q", path, filepath.Dir(path))
	}
	return cfg, err
}

func networkKey(dir string, create bool) (lpcrypto.PrivKey, error) {
	path := filepath.Join(dir, "peer.key")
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

func InitNetwork(root string, base int, public bool) error {
	members := coreMembers
	if public {
		members = publicMembers
	}
	if base < 1 || base > 65536-2-len(members) {
		return errors.New("invalid loopback port range")
	}
	for _, name := range publicMembers {
		path := filepath.Join(root, name, "network.json")
		existing, err := readDevnetConfig(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if existing.Public != public {
			return fmt.Errorf("devnet mode differs from existing configuration in %s", path)
		}
	}
	var topology networkTopology
	for i, name := range members {
		if err := topology.initMember(filepath.Join(root, name), name, i, base, public); err != nil {
			return err
		}
	}
	return nil
}

const operatorConfigFile = "operator.json"

type operatorConfig struct {
	L1References      string `json:",omitempty"`
	PublicKey         hexutil.Bytes
	KMSKeyARN         string `json:",omitempty"`
	KeystoreDirectory string `json:",omitempty"`
	PasswordFile      string `json:",omitempty"`
}

func developmentOperator(dir string, index byte) error {
	path := filepath.Join(dir, operatorConfigFile)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	op, err := crypto.ToECDSA(common.LeftPadBytes([]byte{index}, 32))
	if err != nil {
		return err
	}
	cfg := operatorConfig{PublicKey: crypto.CompressPubkey(&op.PublicKey), KeystoreDirectory: "keystore", PasswordFile: "operator.password"}
	passwordPath := filepath.Join(dir, cfg.PasswordFile)
	password, err := signing.ReadPasswordFile(passwordPath)
	if errors.Is(err, os.ErrNotExist) {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return err
		}
		password = hex.EncodeToString(secret[:])
		err = os.WriteFile(passwordPath, []byte(password), 0600)
	}
	if err != nil {
		return err
	}
	ks := keystore.NewKeyStore(filepath.Join(dir, cfg.KeystoreDirectory), keystore.LightScryptN, keystore.LightScryptP)
	if !ks.HasAddress(crypto.PubkeyToAddress(op.PublicKey)) {
		if _, err := ks.ImportECDSA(op, password); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

type networkTopology struct {
	gateways []string
	archives []string
}

func (t *networkTopology) initMember(dir, name string, i, base int, public bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	key, err := networkKey(dir, true)
	if err != nil {
		return err
	}
	c := config{Public: public, AdminPort: base + 2 + i}
	switch {
	case i < 2:
		id, err := peer.IDFromPrivateKey(key)
		if err != nil {
			return err
		}
		c.Listen = fmt.Sprintf("/ip4/127.0.0.1/udp/%d/quic-v1", base+i)
		if c.Public {
			c.Seeds = t.gateways
		}
		t.gateways = append(t.gateways, c.Listen+"/p2p/"+id.String())
	case i >= len(coreMembers):
		c.Role = RoleArchive
		c.Seeds = t.gateways
		c.Listen = "/ip4/127.0.0.1/udp/0/quic-v1"
		if name != "full" {
			id, err := peer.IDFromPrivateKey(key)
			if err != nil {
				return err
			}
			t.archives = append(t.archives, id.String())
		} else {
			c.Role = RoleFull
			c.Archives = t.archives
		}
	default:
		c.Gateways = t.gateways
		c.Index = uint64(i - 2) // #nosec G115 -- core nodes follow both gateways
		// The published fresh-genesis manifest uses these development-only operators.
		if err := developmentOperator(dir, byte(i-1)); err != nil {
			return err
		} // #nosec G115 -- index of one of the three core nodes
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "network.json"), raw, 0600)
}

func (c config) nodeRole() string {
	switch {
	case c.Role != "":
		return c.Role
	case c.Listen != "":
		return "gateway"
	case c.Index == 0:
		return "validator"
	default:
		return "sequencer"
	}
}

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/metisl2/metis/internal/devnet"
)

func TestInitConfig(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	configs := t.TempDir()
	peerID := func(seed byte) string {
		pk, err := libcrypto.UnmarshalEd25519PrivateKey(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize)))
		if err != nil {
			t.Fatal(err)
		}
		id, err := peer.IDFromPrivateKey(pk)
		if err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	first, second, third := peerID(1), peerID(2), peerID(3)
	seed := func(id string) string { return "/ip4/127.0.0.1/udp/24700/quic-v1/p2p/" + id }
	input := `{
		"Dir": "file-node", "Role": "full", "Network": "approved", "Listen": "/ip4/127.0.0.1/udp/0/quic-v1",
		"Seeds": ["` + seed(first) + `"], "Archives": ["` + first + `"], "ReplayWitnessBytes": 8192,
		"History": {"Witness": 0, "Logs": 50, "DisableLogs": true}
	}`
	config := filepath.Join(configs, "node.json")
	if err := os.WriteFile(config, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir, role, source string
		flags, seeds, archives  []string
		logs                    uint64
		disableLogs             bool
	}{
		{
			name: "JSON only", dir: "file-node", role: "full", source: "approved",
			seeds: []string{seed(first)}, archives: []string{first}, logs: 50, disableLogs: true,
		},
		{
			name: "explicit flags override JSON", dir: "flag-node", role: "archive", source: "override",
			flags: []string{
				"--dir", "flag-node", "--role", "archive", "--network", "override", "--history.logs=0",
				"--history.logs.disable=false", "--seed", seed(third), "--seed", seed(second),
				"--archive", third, "--archive", second,
			},
			seeds: []string{seed(third), seed(second)}, archives: []string{third, second},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"init", "--config", config}, tc.flags...)
			cmd := nodeCommand()
			var stdout bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(work, tc.dir, "network.json"))
			if err != nil {
				t.Fatal(err)
			}
			var cfg initConfig
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			abs := func(path string) string {
				t.Helper()
				resolved, err := filepath.Abs(path)
				if err != nil {
					t.Fatal(err)
				}
				return resolved
			}
			if cfg.Dir != "" || cfg.Role != tc.role || cfg.Network != abs(tc.source) ||
				cfg.Artifacts != abs(devnet.DevelopmentArtifacts) ||
				cfg.AdminPort != 24910 || cfg.ReplayWitnessBytes != 8192 ||
				!slices.Equal(cfg.Seeds, tc.seeds) || !slices.Equal(cfg.Archives, tc.archives) {
				t.Fatalf("unexpected persisted configuration: %s", raw)
			}
			history := cfg.History
			if history.Logs == nil || *history.Logs != tc.logs || history.DisableLogs != tc.disableLogs ||
				history.Witness == nil || *history.Witness != 0 || history.CLState != nil || history.State != nil {
				t.Fatalf("unexpected persisted retention settings: %s", raw)
			}
			keyPath := filepath.Join(work, tc.dir, "peer.key")
			keyBefore, err := os.ReadFile(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			k, err := libcrypto.UnmarshalPrivateKey(keyBefore)
			if err != nil {
				t.Fatal(err)
			}
			id, err := peer.IDFromPrivateKey(k)
			if err != nil || stdout.String() != id.String()+"\n" {
				t.Fatalf("reported PeerID %q, want %s: %v", stdout.String(), id, err)
			}

			cmd = nodeCommand()
			cmd.SetArgs(args)
			if err := cmd.Execute(); !errors.Is(err, os.ErrExist) {
				t.Fatalf("expected existing directory error, got %v", err)
			}
			if key, err := os.ReadFile(keyPath); err != nil || !bytes.Equal(key, keyBefore) {
				t.Fatalf("saved key changed: %v", err)
			}
			if persisted, err := os.ReadFile(filepath.Join(work, tc.dir, "network.json")); err != nil || !bytes.Equal(persisted, raw) {
				t.Fatalf("saved configuration changed: %v", err)
			}
		})
	}
}

func TestInitPartialConfig(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "node")
	config := filepath.Join(root, "init.json")
	if err := os.WriteFile(config, []byte(`{"Network": ".", "AdminPort": 0, "Seeds": null, "Archives": null, "History": {"Witness": null}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := nodeCommand()
	cmd.SetArgs([]string{"init", "--config", config, "--dir", dir, "--admin-port", "25010", "--role", "full",
		"--listen", "/ip4/127.0.0.1/udp/0/quic-v1", "--history.logs=0"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "network.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg devnet.NodeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.AdminPort != 25010 || cfg.History.Logs == nil || *cfg.History.Logs != 0 || cfg.History.Witness != nil {
		t.Fatalf("unexpected persisted configuration: %s", raw)
	}
}

func TestInitRejectsInvalidConfigBeforeCreatingDirectory(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"syntax", `{"History":`, "unexpected EOF"},
		{"unknown field", `{"Archive": []}`, `unknown field "Archive"`},
		{"unknown nested field", `{"History": {"Windwo": 0}}`, `unknown field "Windwo"`},
		{"invalid type", `{"History": {"Witness": "0"}}`, "cannot unmarshal string"},
		{"extra value", `{} {}`, "expected a single JSON object"},
		{"null", `null`, "expected a JSON object"},
		{"null scalar", `{"AdminPort": null}`, "AdminPort cannot be null"},
		{"null history", `{"History": null}`, "History cannot be null"},
		{"null nested scalar", `{"History": {"DisableLogs": null}}`, "History.DisableLogs cannot be null"},
		{"null seed entry", `{"Seeds": [null]}`, "Seeds[0] cannot be null"},
		{"node validation", `{"History": {"Mode": "archive", "Witness": 1}}`, "requires full Witness and state retention"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "node")
			config := filepath.Join(root, "init.json")
			if err := os.WriteFile(config, []byte(tc.input), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := nodeCommand()
			cmd.SetArgs([]string{"init", "--config", config, "--dir", dir, "--role", "full", "--network", ".",
				"--listen", "/ip4/127.0.0.1/udp/0/quic-v1"})
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid config created node directory: %v", err)
			}
		})
	}
}

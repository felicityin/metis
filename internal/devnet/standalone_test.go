package devnet

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInitObserverAddresses(t *testing.T) {
	root := t.TempDir()
	c := NodeConfig{
		Role: RoleArchive, Listen: "/ip6/::/udp/0/quic-v1",
		Announce: "/dns4/node.example/udp/4100/quic-v1", AdminPort: 12345,
		Network: DevelopmentNetwork, Artifacts: DevelopmentArtifacts,
	}
	id, err := InitObserver(filepath.Join(root, "archive"), c)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*NodeConfig)
	}{
		{"DNSADDR listen", func(c *NodeConfig) { c.Listen = "/dnsaddr/node.example/udp/4100/quic-v1" }},
		{"tcp listen", func(c *NodeConfig) { c.Listen = "/ip4/127.0.0.1/tcp/4100" }},
		{"tcp announce", func(c *NodeConfig) { c.Announce = "/ip4/127.0.0.1/tcp/4100" }},
		{"wildcard announce", func(c *NodeConfig) { c.Announce = "/ip4/0.0.0.0/udp/4100/quic-v1" }},
		{"ephemeral announce", func(c *NodeConfig) { c.Announce = "/ip4/127.0.0.1/udp/0/quic-v1" }},
		{"identity only seed", func(c *NodeConfig) { c.Seeds = []string{"/p2p/" + id.String()} }},
		{"tcp seed", func(c *NodeConfig) { c.Seeds = []string{"/ip4/127.0.0.1/tcp/4100/p2p/" + id.String()} }},
		{"duplicate archive", func(c *NodeConfig) { c.Archives = []string{id.String(), id.String()} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := c
			tc.change(&cfg)
			dir := filepath.Join(root, tc.name)
			if _, err := InitObserver(dir, cfg); err == nil {
				t.Fatal("accepted unusable configuration")
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid init claimed data directory", err)
			}
		})
	}
}

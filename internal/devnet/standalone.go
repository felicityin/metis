package devnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	mafmt "github.com/multiformats/go-multiaddr-fmt"
	manet "github.com/multiformats/go-multiaddr/net"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/telemetry"
)

// InitObserver claims a new directory. An existing identity or database is never replaced.
func InitObserver(dir string, c NodeConfig) (peer.ID, error) {
	if err := c.validate(); err != nil {
		return "", err
	}
	if _, err := c.archiveIDs(); err != nil {
		return "", err
	}
	for _, path := range []*string{&c.Network, &c.Artifacts, &c.History.FinalityEvidence, &c.History.SettlementRoute} {
		if *path == "" {
			continue
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return "", err
		}
		*path = absolute
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	key, err := networkKey(dir, true)
	if err != nil {
		return "", err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "network.json"), data, 0600); err != nil {
		return "", err
	}
	complete = true
	return id, nil
}

func (c NodeConfig) validate() error {
	if _, err := c.retention(); err != nil {
		return err
	}
	if c.Role != RoleFull && c.Role != RoleArchive {
		return errors.New("role must be full or archive")
	}
	if c.AdminPort < 1 || c.AdminPort > 65535 {
		return errors.New("invalid admin port")
	}
	listen, err := ma.NewMultiaddr(c.Listen)
	if err != nil || !quicListenAddress.Matches(listen) {
		return fmt.Errorf("invalid QUIC listen address %q", c.Listen)
	}
	if c.Announce != "" {
		addr, err := ma.NewMultiaddr(c.Announce)
		if err != nil || !dialableQUIC(addr) {
			return fmt.Errorf("invalid QUIC announce address %q", c.Announce)
		}
	}
	for _, addr := range c.Seeds {
		info, err := peer.AddrInfoFromString(addr)
		if err != nil || len(info.Addrs) == 0 {
			return fmt.Errorf("invalid bootstrap address %q", addr)
		}
		transport := info.Addrs[0]
		// A DNSADDR record may resolve to a complete QUIC endpoint.
		if !mafmt.Base(ma.P_DNSADDR).Matches(transport) && !dialableQUIC(transport) {
			return fmt.Errorf("invalid QUIC bootstrap address %q", addr)
		}
	}
	if c.Network == "" || c.Artifacts == "" {
		return errors.New("missing genesis material path")
	}
	return nil
}

var (
	quicAddress       = mafmt.And(mafmt.Or(mafmt.IP, mafmt.Base(ma.P_DNS), mafmt.DNS4, mafmt.DNS6), mafmt.Base(ma.P_UDP), mafmt.Base(ma.P_QUIC_V1))
	quicListenAddress = mafmt.Or(quicAddress, mafmt.And(mafmt.Base(ma.P_IP6ZONE), mafmt.Base(ma.P_IP6), mafmt.Base(ma.P_UDP), mafmt.Base(ma.P_QUIC_V1)))
)

func dialableQUIC(addr ma.Multiaddr) bool {
	if !quicAddress.Matches(addr) || manet.IsIPUnspecified(addr) {
		return false
	}
	port, _ := addr.ValueForProtocol(ma.P_UDP)
	return port != "0"
}

func (c NodeConfig) archiveIDs() ([]peer.ID, error) {
	var ids []peer.ID
	for _, raw := range c.Archives {
		id, err := peer.Decode(raw)
		if err != nil || slices.Contains(ids, id) {
			return nil, fmt.Errorf("invalid or duplicate archive identity %q", raw)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func RunObserver(ctx context.Context, dir string, obs telemetry.Config) error {
	c, err := jsonfile.Read[NodeConfig](filepath.Join(dir, "network.json"))
	if err != nil {
		return err
	}
	if err = c.validate(); err != nil {
		return err
	}
	return run(ctx, dir, c.Network, 0, config{NodeConfig: c, Public: true}, obs)
}

func AdminURL(dir string) (string, error) {
	c, err := jsonfile.Read[config](filepath.Join(dir, "network.json"))
	if err != nil {
		return "", err
	}
	key, err := networkKey(dir, false)
	if err != nil {
		return "", err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("http://127.0.0.1:%d/node/%s", c.AdminPort, id), nil
}

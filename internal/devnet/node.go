package devnet

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/signing"
	"github.com/metisl2/metis/l1source"
	metisnode "github.com/metisl2/metis/node"
	"github.com/metisl2/metis/p2p"
	"github.com/metisl2/metis/protocol"
	metisrpc "github.com/metisl2/metis/rpc"
	rolesigner "github.com/metisl2/metis/signer"
	"github.com/metisl2/metis/txpool"
)

func Run(ctx context.Context, dir, sourceDir string, bootstrap uint64) error {
	cfg, err := readDevnetConfig(filepath.Join(dir, "network.json"))
	if err != nil {
		return err
	}
	if cfg.Observer && cfg.Role == "" {
		cfg.Role = RoleArchive
		if len(cfg.Archives) > 0 {
			cfg.Role = RoleFull
		}
	}
	cfg.Artifacts = DevelopmentArtifacts
	return run(ctx, dir, sourceDir, bootstrap, cfg)
}

func run(ctx context.Context, dir, sourceDir string, bootstrap uint64, cfg config) error {
	archives, err := cfg.archiveIDs()
	if err != nil {
		return err
	}
	retention, err := cfg.retention()
	if err != nil {
		return err
	}
	n, img, err := openNodeWithMaterials(dir, sourceDir, cfg.Artifacts)
	if err != nil {
		return err
	}
	defer func() { _ = n.Close() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	replay, err := readReplayConfig(sourceDir, img)
	if err != nil {
		return err
	}
	s := &service{node: n, mu: n.Coordinator(), index: cfg.Index, role: cfg.Role, archives: archives, image: img, retention: retention, replayConfig: &replay, historyWake: make(chan struct{}, 1)}
	if err := s.openHost(cfg, dir); err != nil {
		return err
	}
	defer s.close()
	if cfg.Role != "" {
		if err := s.configureArchives(); err != nil {
			return err
		}
	}
	if err := s.openRole(ctx, cfg, dir, sourceDir, img, bootstrap); err != nil {
		return err
	}
	gateway := cfg.Listen != "" && cfg.Role == ""
	if cfg.Public {
		if err = s.startPublic(ctx, cfg); err != nil {
			return err
		}
		defer func() {
			cancel()
			s.workers.Wait()
			if s.mesh != nil {
				_ = s.mesh.Routing.Close()
			}
		}()
	}
	s.handlers(ctx, gateway)
	closeAdmin, err := s.serveAdmin(ctx, cfg.AdminPort)
	if err != nil {
		return err
	}
	defer closeAdmin()
	var historyWorkers sync.WaitGroup
	historyWorkers.Go(func() { s.maintainHistory(ctx) })
	s.signalHistory()
	defer func() { cancel(); historyWorkers.Wait() }()
	if cfg.Role != "" {
		<-ctx.Done()
		return nil
	}
	return s.operate(ctx, gateway)
}

func (s *service) openHost(cfg config, dir string) error {
	var listen ma.Multiaddr
	var err error
	if cfg.Listen != "" {
		listen, err = ma.NewMultiaddr(cfg.Listen)
		if err != nil {
			return err
		}
	}
	for _, raw := range cfg.Gateways {
		g, err := peer.AddrInfoFromString(raw)
		if err != nil {
			return err
		}
		s.gateways = append(s.gateways, *g)
	}
	key, err := networkKey(dir, false)
	if err != nil {
		return err
	}
	if cfg.Role != "" {
		var announced []ma.Multiaddr
		if cfg.Announce != "" {
			a, err := ma.NewMultiaddr(cfg.Announce)
			if err != nil {
				return err
			}
			announced = append(announced, a)
		}
		s.host, err = p2p.NewPublic(key, s.node.RouteAuthority(), listen, announced...)
	} else {
		s.host, err = p2p.New(key, s.node.RouteAuthority(), listen, s.gateways)
	}
	if err == nil {
		s.host.ConfigureWitnessStore(filepath.Join(dir, "witness-transfer"), cfg.ReplayWitnessBytes)
	}
	return err
}

func signerFinalizedSource(sourceDir string, img *genesis.Image) (l1source.ArchivedFacts, error) {
	anchor := img.Anchor()
	source := l1source.ArchivedFacts{anchor.Finality: anchor}
	for _, file := range []string{"1.history.json", "2.history.json"} {
		hist, err := jsonfile.Read[l1source.History](filepath.Join(sourceDir, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		anchor, err = hist.Successor(img.SourceAuthority(), anchor)
		if err != nil {
			return nil, err
		}
		source[anchor.Finality] = anchor
	}
	return source, nil
}

func (s *service) openSigner(ctx context.Context, dir, sourceDir string, img *genesis.Image) (*rolesigner.Signer, error) {
	source, err := signerFinalizedSource(sourceDir, img)
	if err != nil {
		return nil, err
	}
	cfg, err := jsonfile.Read[operatorConfig](filepath.Join(dir, operatorConfigFile))
	if err != nil {
		return nil, err
	}
	pub, err := crypto.DecompressPubkey(cfg.PublicKey)
	if err != nil {
		return nil, err
	}
	address := crypto.PubkeyToAddress(*pub)
	var backend signing.Backend
	if cfg.KMSKeyARN != "" {
		if cfg.KeystoreDirectory != "" || cfg.PasswordFile != "" {
			return nil, errors.New("operator configuration selects both KMS and Keystore")
		}
		backend, err = signing.OpenKMS(ctx, cfg.KMSKeyARN, address)
	} else {
		if cfg.KeystoreDirectory == "" || cfg.PasswordFile == "" {
			return nil, errors.New("operator Keystore requires directory and password file")
		}
		resolve := func(path string) string {
			if filepath.IsAbs(path) {
				return path
			}
			return filepath.Join(dir, path)
		}
		s.localKey, err = signing.OpenKeystore(resolve(cfg.KeystoreDirectory), resolve(cfg.PasswordFile), address)
		backend = s.localKey
	}
	if err != nil {
		return nil, err
	}
	return rolesigner.Open(filepath.Join(dir, "signer"), backend, pub, source)
}
func (s *service) bootstrap(ctx context.Context, sourceDir string, count uint64) error {
	err := s.node.ReplayDirectory(ctx, sourceDir, count, s.signer)
	if err == nil || errors.Is(err, consensus.ErrSafetyHalt) {
		s.host.Update(s.node.RouteAuthority())
	}
	return err
}

// The member's peer ID and role index are fixed for the lifetime of this service.
func (s *service) operatorRoute(ctx context.Context, auth consensus.RouteAuthority, previous protocol.SignedRoute, now uint64) (protocol.SignedRoute, error) {
	r := &previous.Record
	if r.Instance == auth.Instance && auth.AllowsRegisteredRoute(r, now) && now-r.Issued < protocol.RouteLifetimeSeconds/2 {
		return previous, nil
	}
	return auth.Sign(ctx, s.signer, s.index, []byte(s.host.ID()), now)
}

func (s *service) operate(ctx context.Context, gateway bool) error {
	if gateway {
		return s.updateGateway(ctx)
	}
	var r protocol.SignedRoute
	renew := p2p.Reservations{}
	for ctx.Err() == nil {
		s.mu.Lock()
		auth := s.node.RouteAuthority()
		s.mu.Unlock()
		var err error
		r, err = s.operatorRoute(ctx, auth, r, wallClock{}.Now())
		if err != nil {
			if errors.Is(err, consensus.ErrRouteSignerUnauthorized) {
				s.reconcileRetired(ctx)
			} else if ctx.Err() == nil {
				log.Printf("sign operator route: %v", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		available := s.maintainGateways(ctx, renew, r)
		if available && s.index == 0 {
			if err := s.produce(ctx, auth, r); err != nil && ctx.Err() == nil {
				log.Printf("auction: %v", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}
func (s *service) reconcileRetired(ctx context.Context) {
	for _, g := range s.gateways {
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		if s.host.Connect(attempt, g) == nil {
			_ = s.synchronize(attempt, g, s.index == 0)
		}
		stop()
	}
}

func (s *service) maintainGateways(ctx context.Context, renew p2p.Reservations, r protocol.SignedRoute) bool {
	available := false
	for _, g := range s.gateways {
		err := renew.Ensure(ctx, s.host, g, r)
		if err == nil {
			err = s.synchronize(ctx, g, s.index == 0)
		} else if ctx.Err() == nil && s.host.Network().Connectedness(g.ID) == network.Connected {
			// History remains available while the local signing role is catching up.
			_ = s.synchronize(ctx, g, false)
		}
		if err != nil {
			delete(renew, g.ID)
			continue
		}
		available = true
	}
	return available
}
func (s *service) produce(ctx context.Context, auth consensus.RouteAuthority, r protocol.SignedRoute) error {
	var offers []consensus.Offer
	for idx := range auth.Operators {
		if idx > 0 {
			circuit := p2p.AuctionCircuit{
				Host: s.host, Gateways: s.gateways, Target: idx, Route: r,
			}
			offers = append(offers, consensus.Offer{Index: idx, Direct: circuit})
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.node.OnPublicAuction = func(a protocol.PublicAuction) {
		ref, err := p2p.AuctionReference(&a)
		if err != nil {
			return
		}
		if _, err = s.active.PutVerified(ref, &a); err != nil {
			return
		}
		_ = s.auctionOut.Publish(ref, &p2p.AuctionEnvelope{Route: r, Auction: a})
	}
	raw, err := s.node.ProduceAuction(ctx, wallClock{}, s.signer, offers)
	if err != nil {
		return err
	}
	if err = s.node.Import(ctx, raw); err != nil {
		return err
	}
	s.signalHistory()
	s.active.Installed(s.node.Head().H)
	s.host.Update(s.node.RouteAuthority())
	return nil
}
func (s *service) close() {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	_ = s.host.Close()
	if s.pool != nil {
		_ = s.pool.Close()
	}
	if s.signer != nil {
		_ = s.signer.Close()
	}
	if s.localKey != nil {
		_ = s.localKey.Lock()
	}
}

func openNode(dir, sourceDir string) (*metisnode.Node, *genesis.Image, error) {
	return openNodeWithMaterials(dir, sourceDir, DevelopmentArtifacts)
}
func openNodeWithMaterials(dir, sourceDir, artifacts string) (*metisnode.Node, *genesis.Image, error) {
	img, err := genesis.BuildInstalled(sourceDir, artifacts)
	if err != nil {
		return nil, nil, err
	}
	if err = metisnode.ResumeSnapshot(dir, img); err != nil {
		return nil, nil, err
	}
	if _, err = fs.Stat(os.DirFS(dir), "genesis"); errors.Is(err, os.ErrNotExist) {
		if img.Commitments.MigrationManifestHash != (common.Hash{}) {
			return nil, nil, errors.New("install verified migration Genesis offline before startup")
		}
		if err = img.Install(dir); err != nil {
			return nil, nil, err
		}
	}
	n, err := metisnode.OpenNode(dir, img)
	if err != nil {
		return nil, nil, err
	}
	return n, img, nil
}

// readReplayConfig keeps the exact network files for metis_getReplayConfig.
// Provers consume authority.json and evidence.json as text, so the bytes are kept
// verbatim; commitments.json must still match the authenticated image.
func readReplayConfig(network string, img *genesis.Image) (metisrpc.ReplayConfig, error) {
	var c metisrpc.ReplayConfig
	for _, f := range []struct {
		name string
		dst  *hexutil.Bytes
	}{{"manifest.json", &c.Manifest}, {"authority.json", &c.Authority}, {"evidence.json", &c.Evidence}, {"commitments.json", &c.Commitments}} {
		raw, err := os.ReadFile(filepath.Join(network, f.name)) // #nosec G304 -- operator-selected network directory.
		if err != nil {
			return c, err
		}
		*f.dst = raw
	}
	var commitments genesis.Commitments
	if err := json.Unmarshal(c.Commitments, &commitments); err != nil {
		return c, err
	}
	if commitments != img.Commitments {
		return c, errors.New("commitments.json differs from the installed image")
	}
	return c, nil
}

func (s *service) updateGateway(ctx context.Context) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			s.mu.Lock()
			s.host.Update(s.node.RouteAuthority())
			s.mu.Unlock()
		}
	}
}

func (s *service) openRole(ctx context.Context, cfg config, dir, sourceDir string, img *genesis.Image, bootstrap uint64) error {
	var err error
	if cfg.Listen != "" {
		if cfg.Public {
			s.pool, err = txpool.New(s.node.InstalledView, common.Address{})
		}
		return err
	}
	s.signer, err = s.openSigner(ctx, dir, sourceDir, img)
	if err != nil {
		return err
	}
	if s.index == 0 {
		return s.bootstrap(ctx, sourceDir, bootstrap)
	}
	s.pool, err = txpool.New(s.node.InstalledView, s.signer.Address())
	return err
}

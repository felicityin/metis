package devnet

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	lpcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/signing"
	"github.com/metisl2/metis/internal/telemetry"
	"github.com/metisl2/metis/internal/testarchive"
	"github.com/metisl2/metis/internal/testsigner"
	"github.com/metisl2/metis/l1source"
	"github.com/metisl2/metis/p2p"
	"github.com/metisl2/metis/protocol"
	metisrpc "github.com/metisl2/metis/rpc"
	"github.com/metisl2/metis/txpool"
)

// The two archives contain different signed results for H1 on the same Genesis.
func TestSyncForkEvidence(t *testing.T) {
	t.Chdir("../..")
	nodes := archivedServices(t, "consensus", "normal", "normal")
	remote := nodes[0]
	info := peer.AddrInfo{ID: remote.host.ID(), Addrs: remote.host.Addrs()}
	for j, ahead := range []bool{false, true} {
		local := nodes[j+1]
		if err := local.host.Connect(t.Context(), info); err != nil {
			t.Fatal(err)
		}
		// A false status backed by the local original must not halt this node.
		obj, err := local.history.Object(1)
		if err != nil {
			t.Fatal(err)
		}
		remote.host.Handle(p2p.History, func(peer.ID, []byte) ([]byte, error) { return protocol.MarshalSSZ(&obj.Manifest) })
		remote.host.Handle(p2p.Chunk, func(_ peer.ID, raw []byte) ([]byte, error) {
			var req p2p.ChunkRequest
			if err := p2p.Decode(raw, &req); err != nil {
				return nil, err
			}
			return obj.Chunk(req)
		})
		if err := local.synchronize(t.Context(), info, false); err == nil || errors.Is(err, consensus.ErrSafetyHalt) {
			t.Fatalf("unsigned head mismatch: %v", err)
		}
		remote.handlers(t.Context(), true)
		if ahead {
			dir := unpackHistory(t, "consensus")
			if err := remote.bootstrap(t.Context(), dir, 2); err != nil {
				t.Fatal(err)
			}
		}
		if err := local.synchronize(t.Context(), info, false); !errors.Is(err, consensus.ErrSafetyHalt) {
			t.Fatalf("signed fork at overlap (peer ahead=%t): %v", ahead, err)
		}
		if len(local.node.RouteAuthority().Operators) != 0 {
			t.Fatal("halted node still authorizes core routes")
		}
	}
}

func unpackHistory(t *testing.T, archive string) string {
	t.Helper()
	dir := t.TempDir()
	testarchive.Extract(t, "spec/testvectors/"+archive+"-history.tar.gz", dir)
	return dir
}

// Open the independent PathDBs before replay so their history indexers initialize concurrently.
func archivedServices(t *testing.T, archives ...string) []*service {
	t.Helper()
	nodes := make([]*service, len(archives))
	for i := range nodes {
		nodes[i] = serviceAtGenesis(t, "spec/genesis", "")
	}
	for i, s := range nodes {
		if err := s.bootstrap(t.Context(), unpackHistory(t, archives[i]), 1); err != nil {
			t.Fatal(err)
		}
		s.handlers(t.Context(), true)
	}
	return nodes
}

func serviceAtGenesis(t *testing.T, sourceDir, role string) *service {
	t.Helper()
	return serviceAtDataDir(t, t.TempDir(), sourceDir, role)
}

func serviceAtDataDir(t *testing.T, dir, sourceDir, role string) *service {
	t.Helper()
	n, img, err := openNodeWithMaterials(t.Context(), dir, sourceDir, DevelopmentArtifacts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	key, _, err := lpcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	listen := ma.StringCast("/ip4/127.0.0.1/udp/0/quic-v1")
	var h *p2p.Host
	if role == "" {
		h, err = p2p.New(key, n.RouteAuthority(), listen, nil)
	} else {
		h, err = p2p.NewPublic(key, n.RouteAuthority(), listen)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return &service{role: role, node: n, mu: n.Coordinator(), host: h, image: img}
}

func TestOpenCatchesUpThroughSecondGateway(t *testing.T) {
	t.Chdir("../..")
	peersAtHeightOne := archivedServices(t, "consensus", "consensus", "consensus")
	local := peersAtHeightOne[0]
	first := peersAtHeightOne[1]
	second := peersAtHeightOne[2]
	if err := second.bootstrap(t.Context(), unpackHistory(t, "consensus"), 2); err != nil {
		t.Fatal(err)
	}
	for _, g := range []*service{first, second} {
		info := peer.AddrInfo{ID: g.host.ID(), Addrs: g.host.Addrs()}
		if err := local.host.Connect(t.Context(), info); err != nil {
			t.Fatal(err)
		}
		local.gateways = append(local.gateways, info)
	}
	open := protocol.SignedOpen{Open: protocol.Open{Parent: second.node.Head()}}
	if _, err := local.receiveOpen(t.Context(), first.host.ID(), protocol.SignedRoute{}, &open); err == nil {
		t.Fatal("unsigned Open received a bid")
	}
	if local.node.Head() != second.node.Head() {
		t.Fatal("first gateway behind signed history prevented catch-up")
	}
}

func TestInitPreservesRotatedOperator(t *testing.T) {
	dir := t.TempDir()
	if err := InitNetwork(dir, 24700, false); err != nil {
		t.Fatal(err)
	}
	member := filepath.Join(dir, "validator")
	cfg, err := jsonfile.Read[operatorConfig](filepath.Join(member, operatorConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pw, err := os.ReadFile(filepath.Join(member, cfg.PasswordFile))
	if err != nil {
		t.Fatal(err)
	}
	ks := keystore.NewKeyStore(filepath.Join(member, cfg.KeystoreDirectory), keystore.LightScryptN, keystore.LightScryptP)
	if _, err := ks.ImportECDSA(key, string(pw)); err != nil {
		t.Fatal(err)
	}
	cfg.PublicKey = crypto.CompressPubkey(&key.PublicKey)
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(member, operatorConfigFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := InitNetwork(dir, 24700, false); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(filepath.Join(member, operatorConfigFile))
	if err != nil || !bytes.Equal(actual, raw) {
		t.Fatal("rotated operator configuration changed", err)
	}
	backend, err := signing.OpenKeystore(filepath.Join(member, cfg.KeystoreDirectory), filepath.Join(member, cfg.PasswordFile), crypto.PubkeyToAddress(key.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.Lock(); err != nil {
		t.Fatal(err)
	}
}

func TestInitRejectsConflictingModeBeforeWrites(t *testing.T) {
	for _, tc := range []struct {
		member              string
		existing, requested bool
	}{
		{"sequencer-b", false, true},
		{"full", true, false},
	} {
		t.Run(tc.member, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, tc.member)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			data := fmt.Appendf(nil, `{"Public":%t}`, tc.existing)
			path := filepath.Join(dir, "network.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := InitNetwork(root, 24700, tc.requested); err == nil {
				t.Fatal("reinitialized a directory belonging to another mode")
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 || entries[0].Name() != tc.member {
				t.Fatalf("initialized nodes before checking all existing configs: %v %v", entries, err)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("conflicting config changed: %s %v", got, err)
			}
		})
	}
}

func TestDevnetRejectsStandaloneDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sequencer-b")
	_, err := InitObserver(dir, NodeConfig{
		Role: RoleArchive, Listen: "/ip4/127.0.0.1/udp/0/quic-v1", AdminPort: 24910,
		Network: "spec/genesis", Artifacts: DevelopmentArtifacts,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "network.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = InitNetwork(root, 24700, false); err == nil {
		t.Fatal("devnet init accepted standalone data directory")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("standalone config changed", err)
	}
	if _, err = os.Stat(filepath.Join(root, "relay-a")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("devnet initialized another member", err)
	}
	if err = Run(t.Context(), dir, "", 0, telemetry.Config{}); err == nil || !strings.Contains(err.Error(), "standalone") {
		t.Fatalf("expected standalone directory rejection, got %v", err)
	}
}

func TestCrossNetworkHistory(t *testing.T) {
	t.Chdir("../..")
	source := unpackHistory(t, "source")
	local := serviceAtGenesis(t, source, RoleFull)
	remote := serviceAtGenesis(t, source, RoleArchive)
	if err := remote.bootstrap(t.Context(), source, 1); err != nil {
		t.Fatal(err)
	}
	remote.handlers(t.Context(), false)
	addr := peer.AddrInfo{ID: remote.host.ID(), Addrs: remote.host.Addrs()}
	if err := local.host.Connect(t.Context(), addr); err != nil {
		t.Fatal(err)
	}
	if err := local.synchronize(t.Context(), addr, false); err != nil || local.node.Head() != remote.node.Head() {
		t.Fatalf("same-network replay: %v", err)
	}
	network := t.TempDir()
	for _, name := range []string{"authority.json", "evidence.json"} {
		if err := os.Link(filepath.Join(source, name), filepath.Join(network, name)); err != nil {
			t.Fatal(err)
		}
	}
	template := filepath.Join(source, "manifest.json")
	for range 2 {
		if err := PrepareManifest(network, template, 0); err != nil {
			t.Fatal(err)
		}
	}
	img, err := genesis.BuildNetwork(network, DevelopmentArtifacts)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(img.Commitments)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(network, "commitments.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	foreign := serviceAtGenesis(t, network, RoleFull)
	if foreign.node.Config().ChainID.Cmp(local.node.Config().ChainID) != 0 ||
		foreign.node.RouteAuthority().Instance == local.node.RouteAuthority().Instance {
		t.Fatal("expected independent instances with the same EVM chain ID")
	}
	if err := foreign.host.Connect(t.Context(), addr); err != nil {
		t.Fatal(err)
	}
	if err := foreign.synchronize(t.Context(), addr, false); err == nil || !strings.Contains(err.Error(), "protocols not supported") || foreign.node.Head().H != 0 {
		t.Fatalf("cross-network history: head %v, error %v", foreign.node.Head(), err)
	}
}

func TestFinalizedWithOfficialDAGap(t *testing.T) {
	work := os.Getenv("METIS_SETTLEMENT_GAP")
	if work == "" {
		t.Skip("requires live cross-fork settlement")
	}
	t.Chdir("../..")
	source := filepath.Join(work, "source")
	archive := serviceAtDataDir(t, filepath.Join(work, "producer"), source, RoleArchive)
	archive.handlers(t.Context(), false)
	dir := t.TempDir()
	full := serviceAtDataDir(t, dir, source, RoleFull)
	remote := peer.AddrInfo{ID: archive.host.ID(), Addrs: archive.host.Addrs()}
	if err := full.host.Connect(t.Context(), remote); err != nil {
		t.Fatal(err)
	}
	if err := full.synchronize(t.Context(), remote, false); err != nil {
		t.Fatal(err)
	}
	if full.node.Head() != archive.node.Head() || full.node.Head().H != 5 {
		t.Fatal("Full did not install the five signed records")
	}
	pool, err := txpool.New(full.node.InstalledView, common.Address{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	server, err := metisrpc.NewServer(full.node.InstalledView, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	http := httptest.NewServer(server)
	defer http.Close()
	if out, err := exec.CommandContext(t.Context(), "node", "tools/da/verify-finality-gap.mjs", work, dir, http.URL).CombinedOutput(); err != nil {
		t.Fatalf("settlement observer: %v\n%s", err, out)
	}
}

func TestDevelopmentOperatorPasswordFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "operator.password"), []byte("dev pass \r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := developmentOperator(dir, 1); err != nil {
		t.Fatal(err)
	}
	cfg, err := jsonfile.Read[operatorConfig](filepath.Join(dir, operatorConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := crypto.DecompressPubkey(cfg.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	key, err := signing.OpenKeystore(filepath.Join(dir, cfg.KeystoreDirectory), filepath.Join(dir, cfg.PasswordFile), crypto.PubkeyToAddress(*pub))
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Lock(); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorRouteRenewal(t *testing.T) {
	t.Chdir("../..")
	s := serviceAtGenesis(t, DevelopmentNetwork, "")
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	s.signer, err = testsigner.Open(t.TempDir(), key, l1source.ArchivedFacts{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.signer.Close() })
	auth := consensus.RouteAuthority{Operators: map[uint64][33]byte{0: [33]byte(s.signer.PublicKey())}}
	const issued = 100
	first, err := s.operatorRoute(t.Context(), auth, protocol.SignedRoute{}, issued)
	if err != nil {
		t.Fatal(err)
	}
	offline, cancel := context.WithCancel(t.Context())
	cancel()
	got, err := s.operatorRoute(offline, auth, first, issued+1)
	if err != nil || got.Signature != first.Signature {
		t.Fatalf("cached route required backend: %v", err)
	}
	renewAt := issued + protocol.RouteLifetimeSeconds/2
	if _, err := s.operatorRoute(offline, auth, first, renewAt); !errors.Is(err, context.Canceled) {
		t.Fatalf("renewal hid backend error: %v", err)
	}
	got, err = s.operatorRoute(t.Context(), auth, first, renewAt)
	if err != nil || got.Record.Issued != renewAt {
		t.Fatalf("route was not renewed: %v", err)
	}
	delete(auth.Operators, 0)
	if _, err := s.operatorRoute(t.Context(), auth, got, renewAt+1); !errors.Is(err, consensus.ErrRouteSignerUnauthorized) {
		t.Fatalf("cached route survived revocation: %v", err)
	}
}

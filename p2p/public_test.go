package p2p

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	pubsubpb "github.com/libp2p/go-libp2p-pubsub/pb"
	lpcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoremem"
	mocknet "github.com/libp2p/go-libp2p/p2p/net/mock"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/internal/jsonfile"
)

func TestPublicGossipIdentity(t *testing.T) {
	v, err := jsonfile.Read[struct {
		Active struct {
			Topic, SSZ string
			MessageID  common.Hash
		}
		Instance, TransactionHash, MessageID common.Hash
		Topic, Envelope                      string
	}]("../spec/testvectors/public-wire.json")
	if err != nil {
		t.Fatal(err)
	}
	h := Host{instance: v.Instance}
	m := pubsubpb.Message{Topic: &v.Topic, Data: common.FromHex(v.Envelope)}
	id := common.BytesToHash([]byte(h.gossipID(&m)))
	if id != v.MessageID || id == v.TransactionHash {
		t.Fatal("gossip identity differs", id)
	}
	active := pubsubpb.Message{Topic: &v.Active.Topic, Data: common.FromHex(v.Active.SSZ)}
	if common.BytesToHash([]byte(h.gossipID(&active))) != v.Active.MessageID {
		t.Fatal("auction gossip identity differs")
	}
	v.Topic += "/other"
	if h.gossipID(&m) == string(id[:]) {
		t.Fatal("topic not bound")
	}
}

func TestPublicRoutingAddresses(t *testing.T) {
	ps, err := pstoremem.NewPeerstore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ps.Close() }()
	view := publicStore{ps, "/test/public/meshsub"}
	addr := ma.StringCast("/ip4/127.0.0.1/udp/1/quic-v1")
	for _, id := range []peer.ID{"core", "public"} {
		ps.AddAddr(id, addr, time.Hour)
	}
	if err := ps.SetProtocols("public", view.mesh); err != nil {
		t.Fatal(err)
	}
	if len(view.PeerInfo("core").Addrs) != 0 || len(view.PeerInfo("public").Addrs) != 1 {
		t.Fatal("DHT exact-peer address isolation failed")
	}
}

func TestPublicAnnouncedAddress(t *testing.T) {
	key, _, err := lpcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	advertised := ma.StringCast("/ip4/192.0.2.1/udp/49000/quic-v1")
	h, err := NewPublic(key, consensus.RouteAuthority{}, ma.StringCast("/ip4/127.0.0.1/udp/0/quic-v1"), advertised)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	if addrs := h.Addrs(); len(addrs) != 1 || !addrs[0].Equal(advertised) {
		t.Fatalf("advertised %v", addrs)
	}
}

func TestPublicGossipHasNoAuthor(t *testing.T) {
	key, _, err := lpcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewPublic(key, consensus.RouteAuthority{}, ma.StringCast("/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	accept := func(context.Context, peer.ID, *pubsub.Message) pubsub.ValidationResult {
		return pubsub.ValidationAccept
	}
	mesh, err := h.JoinPublic(ctx, nil, accept, accept, accept)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mesh.Routing.Close() }()
	sub, err := mesh.Transactions.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	if err := mesh.Transactions.Publish(ctx, []byte("tx")); err != nil {
		t.Fatal(err)
	}
	msg, err := sub.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.From != nil || msg.Seqno != nil || msg.Key != nil || msg.Signature != nil {
		t.Fatal("public gossip contains publisher metadata")
	}
}

func TestBusyGatewayGetsLatestAuction(t *testing.T) {
	slow, fast := make(chan pendingAuction, 1), make(chan pendingAuction, 1)
	queues := AuctionPublisher{[]auctionPeerQueue{{pending: slow}, {pending: fast}}}
	for round := range uint64(4) {
		msg := pendingAuction{ref: AuctionRef{Height: 3, Round: round}}
		queues.enqueue(msg)
		if (<-fast).ref != msg.ref {
			t.Fatal("busy gateway delayed available gateway")
		}
	}
	if got := (<-slow).ref.Round; got != 3 {
		t.Fatalf("busy gateway kept round %d", got)
	}
}

func TestPublicPeerScore(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	net := mocknet.New()
	defer func() { _ = net.Close() }()
	sender, err := net.GenPeer()
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := net.GenPeer()
	if err != nil {
		t.Fatal(err)
	}
	if err = net.LinkAll(); err != nil {
		t.Fatal(err)
	}
	const prefix = "/test/public"
	name := prefix + "/" + publicTxTopic
	scores := make(chan float64, 1)
	report := func(snapshot map[peer.ID]float64) {
		if score, ok := snapshot[sender.ID()]; ok {
			select {
			case scores <- score:
			default:
			}
		}
	}
	ps, err := pubsub.NewGossipSub(ctx, receiver, publicPeerScore(prefix), pubsub.WithPeerScoreInspect(report, 10*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan byte, 2)
	if err := ps.RegisterTopicValidator(name, func(_ context.Context, _ peer.ID, msg *pubsub.Message) pubsub.ValidationResult {
		seen <- msg.Data[0]
		if msg.Data[0] == 0 {
			return pubsub.ValidationIgnore
		}
		return pubsub.ValidationReject
	}); err != nil {
		t.Fatal(err)
	}
	topic, err := ps.Join(name)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := topic.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	out, err := pubsub.NewGossipSub(ctx, sender, pubsub.WithFloodPublish(true))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := out.Join(name)
	if err != nil {
		t.Fatal(err)
	}
	senderSub, err := pub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer senderSub.Cancel()
	if err := net.ConnectAllButSelf(); err != nil {
		t.Fatal(err)
	}
	for _, value := range []byte{0, 1} {
		if err := pub.Publish(ctx, []byte{value}, pubsub.WithReadiness(pubsub.MinTopicSize(1))); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-seen:
			if got != value {
				t.Fatal(got)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		for {
			select {
			case s := <-scores:
				if value == 0 && s != 0 {
					t.Fatalf("ignored message penalized: %v", s)
				}
				if value == 1 && s == 0 {
					continue
				}
				if value == 1 && (s >= 0 || s < -1) {
					t.Fatalf("invalid message score %v", s)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			break
		}
	}
}

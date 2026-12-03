package p2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"sync/atomic"
	"testing"

	lpcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/storage"
)

func TestSegmentedReplayTransport(t *testing.T) {
	newPeer := func() *Host {
		key, _, err := lpcrypto.GenerateEd25519Key(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		h, err := NewPublic(key, consensus.RouteAuthority{}, ma.StringCast("/ip4/127.0.0.1/udp/0/quic-v1"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	server, client := newPeer(), newPeer()
	b := storage.ReplayBundle{Record: []byte("signed record"), Source: []byte("source"), Witness: make([]byte, storage.WitnessSegmentBytes+chunkBytes+19)}
	for i := range b.Witness {
		b.Witness[i] = byte(i % 251)
	}
	dir := t.TempDir()
	connect := func(c *Host) {
		if err := c.Connect(t.Context(), peer.AddrInfo{ID: server.ID(), Addrs: server.Addrs()}); err != nil {
			t.Fatal(err)
		}
	}
	connect(client)
	client.ConfigureWitnessStore(dir, uint64(len(b.Witness)-1))
	archive := server.ServeHistory(func(uint64) (storage.ReplayBundle, error) { return b, nil })
	if _, err := client.FetchBundle(t.Context(), server.ID(), 1); err == nil {
		t.Fatal("local replay budget ignored")
	}
	client.ConfigureWitnessStore(dir, uint64(len(b.Witness)))
	var first, damaged atomic.Int32
	server.Handle(Chunk, func(p peer.ID, raw []byte) ([]byte, error) {
		var q ChunkRequest
		if err := Decode(raw, &q); err != nil {
			return nil, err
		}
		data, err := archive.Chunk(p, raw)
		if q.Part == 1 && q.Position == 0 {
			first.Add(1)
		}
		if q.Part == 1 && q.Position == 3 && damaged.Add(1) == 1 {
			data = bytes.Clone(data)
			data[0] ^= 0xff
		}
		return data, err
	})
	if _, err := client.FetchBundle(t.Context(), server.ID(), 1); !errors.Is(err, ErrInvalidBundle) ||
		err.Error() != ErrInvalidBundle.Error()+": history chunk differs from manifest" {
		t.Fatalf("bad chunk: %v", err)
	}
	// Fresh client recreates the transfer state from its durable prefix.
	restarted := newPeer()
	restarted.ConfigureWitnessStore(dir, uint64(len(b.Witness)))
	connect(restarted)
	got, err := restarted.FetchBundle(t.Context(), server.ID(), 1)
	if err != nil || !bytes.Equal(got.Witness, b.Witness) || !bytes.Equal(got.Record, b.Record) || !bytes.Equal(got.Source, b.Source) || first.Load() != 1 {
		t.Fatalf("resumed archive %d, first chunk requests %d, %v", len(got.Witness), first.Load(), err)
	}

	// Production publication protocol sends bounded segments and only installs after the full digest agrees.
	var accepted atomic.Int32
	server.ConfigureWitnessStore(t.TempDir(), uint64(len(b.Witness)))
	server.ServePublication(t.Context(), func(peer.ID, *ReplayPublication) error { return nil }, func(_ context.Context, _ peer.ID, m *ReplayPublication) error {
		if !bytes.Equal(m.Bundle.Record, b.Record) || !bytes.Equal(m.Bundle.Source, b.Source) || !bytes.Equal(m.Bundle.Witness, b.Witness) {
			return errors.New("unexpected assembled publication")
		}
		accepted.Add(1)
		return nil
	})
	send := func(part uint64, damage bool) (uint64, error) {
		payload, index, err := b.TransportPart(part)
		if err != nil {
			t.Fatal(err)
		}
		if part == 2 {
			payload.Record, payload.Source = b.Record, b.Source
		}
		if damage {
			payload.Witness = bytes.Clone(payload.Witness)
			payload.Witness[0] ^= 1
		}
		msg := ReplayPublication{Height: 1, Part: part, Witness: index, Bundle: payload}
		raw, err := protocol.MarshalSSZ(&msg)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := client.Call(t.Context(), server.ID(), Publish, raw)
		var next uint64
		if err == nil && len(reply) > 0 {
			err = Decode(reply, &next)
		}
		return next, err
	}
	for _, tc := range []struct {
		part, next     uint64
		damage, reject bool
	}{{0, 1, false, false}, {1, 2, false, false}, {0, 2, false, false}, {2, 0, true, true}, {0, 1, false, false}, {1, 2, false, false}} {
		next, err := send(tc.part, tc.damage)
		if next != tc.next || (err != nil) != tc.reject {
			t.Fatalf("publication part %d: next=%d err=%v", tc.part, next, err)
		}
	}
	if err := client.publishHeight(t.Context(), server.ID(), 1, func(height, part uint64) (ReplayPublication, error) {
		payload, index, err := b.TransportPart(part)
		return ReplayPublication{Height: height, Part: part, Witness: index, Bundle: payload}, err
	}); err != nil {
		t.Fatal(err)
	}
	if accepted.Load() != 1 {
		t.Fatal("unexpected completed installations", accepted.Load())
	}
}

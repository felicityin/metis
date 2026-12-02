package protocol_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/metisl2/metis/protocol"
)

func TestIdentityVectors(t *testing.T) {
	var vectors struct {
		Hashes []struct {
			Name  string
			Bytes []byte
			Hex   string
		}
		InvalidLengths []int `json:"invalid_lengths"`
		Bindings       []struct {
			Network, Protocol, Execution string
			SameNetwork                  bool `json:"same_network"`
			SameProfile                  bool `json:"same_profile"`
		}
	}
	data, err := os.ReadFile("../spec/testvectors/identity.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	values := make(map[string]protocol.Hash)
	for _, v := range vectors.Hashes {
		h, err := protocol.HashFromBytes(v.Bytes)
		if err != nil || hex.EncodeToString(h[:]) != v.Hex {
			t.Fatalf("%s: got %x, %v; want %s", v.Name, h, err, v.Hex)
		}
		values[v.Name] = h
	}
	for _, n := range vectors.InvalidLengths {
		if _, err := protocol.HashFromBytes(make([]byte, n)); !errors.Is(err, protocol.ErrHashLength) {
			t.Fatalf("length %d: got %v, want ErrHashLength", n, err)
		}
	}
	lookup := func(name string) protocol.Hash {
		t.Helper()
		h, ok := values[name]
		if !ok {
			t.Fatalf("unknown vector %q", name)
		}
		return h
	}
	var baseNetwork protocol.NetworkInstanceID
	var baseProfile protocol.Profile
	for i, b := range vectors.Bindings {
		network := protocol.NetworkInstanceID(lookup(b.Network))
		profile := protocol.Profile{Protocol: protocol.ProtocolProfileID(lookup(b.Protocol)), Execution: protocol.ExecutionProfileID(lookup(b.Execution))}
		if i == 0 {
			baseNetwork, baseProfile = network, profile
		}
		if (network == baseNetwork) != b.SameNetwork || (profile == baseProfile) != b.SameProfile {
			t.Fatalf("binding %d: want same network=%t, same profile=%t", i, b.SameNetwork, b.SameProfile)
		}
	}
}

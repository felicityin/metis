package protocol_test

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/metisl2/metis/protocol"
)

func TestBlockDigests(t *testing.T) {
	data, err := os.ReadFile("../spec/testvectors/block.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name               string
		HeaderRoot         string `json:"header_root"`
		BlockIDDomain      string `json:"block_id_domain"`
		BlockSigningDomain string `json:"block_signing_domain"`
		BlockID            string `json:"block_id"`
		SignDigest         string `json:"sign_digest"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			parse := func(s string) protocol.Hash {
				t.Helper()
				b, err := hex.DecodeString(s)
				if err != nil {
					t.Fatal(err)
				}
				h, err := protocol.HashFromBytes(b)
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			root := protocol.HeaderRoot(parse(v.HeaderRoot))
			id := protocol.DeriveBlockID(root, protocol.BlockIDDomain(parse(v.BlockIDDomain)))
			if want := protocol.BlockID(parse(v.BlockID)); id != want {
				t.Errorf("BlockID: got %x, want %x", id, want)
			}
			digest := protocol.DeriveSignDigest(root, protocol.BlockSigningDomain(parse(v.BlockSigningDomain)))
			if want := protocol.SignDigest(parse(v.SignDigest)); digest != want {
				t.Errorf("SignDigest: got %x, want %x", digest, want)
			}
		})
	}
}

func TestKeccak256(t *testing.T) {
	var vectors []struct {
		InputHex string `json:"input_hex"`
		Digest   string
	}
	data, err := os.ReadFile("../spec/testvectors/keccak256.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		input, err := hex.DecodeString(v.InputHex)
		if err != nil {
			t.Fatal(err)
		}
		digest := protocol.Keccak256(input)
		if hex.EncodeToString(digest[:]) != v.Digest {
			t.Errorf("Keccak256(%x) = %x, want %s", input, digest, v.Digest)
		}
	}
}

package imt

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestEpoch(t *testing.T) {
	raw, err := os.ReadFile("../../spec/testvectors/imt/epoch.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Count uint64
		Root  common.Hash
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	e, err := NewEpoch(300, common.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	leaf := func(i uint64) common.Hash { return common.BigToHash(new(big.Int).SetUint64(i + 1)) }
	for _, c := range cases {
		for e.count < c.Count {
			if err = e.Append(leaf(e.count)); err != nil {
				t.Fatal(err)
			}
		}
		if e.Root() != c.Root {
			t.Fatalf("root at %d", c.Count)
		}
	}
	if err = e.Append(leaf(300)); err == nil {
		t.Fatal("append to full epoch")
	}
	for _, c := range cases {
		for i := uint64(0); i < c.Count; i++ {
			p, err := e.Proof(c.Count, i)
			if err != nil || !Verify(c.Root, leaf(i), c.Count, i, p) {
				t.Fatalf("proof %d/%d: %v", i, c.Count, err)
			}
		}
	}
	for _, c := range []struct {
		count, index uint64
		level        uint8
		want         int
	}{{255, 0, 0, 255}, {256, 0, 0, 256}, {257, 1, 0, 1}, {300, 1, 0, 44}, {300, 0, 8, 1}} {
		tile, err := e.Tile(c.count, c.level, c.index)
		if err != nil || len(tile) != c.want {
			t.Fatal(c, err)
		}
	}
}

func TestHistoricalRange(t *testing.T) {
	e, err := NewEpoch(7, common.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 7; i++ {
		if err = e.Append(common.BigToHash(big.NewInt(i))); err != nil {
			t.Fatal(err)
		}
	}
	aux, err := e.RangeProof(5, 1, 3)
	if err != nil || len(aux) != 31 {
		t.Fatal(len(aux), err)
	}
	digest := crypto.NewKeccakState()
	for _, node := range aux {
		digest.Write(node[:])
	}
	if common.BytesToHash(digest.Sum(nil)) != common.HexToHash("0x8fd3daf3e5b187a5d6324a28260fdb628dfdcf8559f8a82c0f5e52a491838129") {
		t.Fatal("wrong boundary nodes")
	}
	root := e.subtree(5, 0, Depth)
	leaves := []common.Hash{common.BigToHash(big.NewInt(2)), common.BigToHash(big.NewInt(3)), common.BigToHash(big.NewInt(4))}
	if !VerifyRange(root, 5, 1, leaves, aux) || VerifyRange(root, 5, 2, leaves, aux) || VerifyRange(root, 5, 1, leaves, aux[1:]) || VerifyRange(root, 5, 1, leaves, append(aux, common.Hash{})) {
		t.Fatal("incorrect acceptance of historical range boundaries")
	}
	for _, v := range [][3]uint64{{5, 3, 3}, {5, 1, 0}, {8, 0, 1}, {5, 1, ^uint64(0)}} {
		if _, err = e.RangeProof(v[0], v[1], v[2]); err == nil {
			t.Fatalf("accepted %v", v)
		}
	}
}

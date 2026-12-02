package p2p

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/protocol"
)

func TestTransactionResponse(t *testing.T) {
	// EIP-2718 envelopes from independent DA fee vectors.
	a := common.FromHex("0xdf80018252089400000000000000000000000000000000000000008080808080")
	b := common.FromHex("0x02e4010102078255f0940000000000000000000000000000000000000000038200ffc0808080")
	ah, bh := crypto.Keccak256Hash(a), crypto.Keccak256Hash(b)
	q := TxPullRequest{Hashes: []common.Hash{ah, bh}, Budget: uint32(len(a) + len(b))}
	for _, tc := range []struct {
		name  string
		items [][]byte
		valid bool
	}{
		{"reordered", [][]byte{b, a}, true}, {"partial", [][]byte{b}, true}, {"absent", nil, true}, {"duplicate", [][]byte{a, a}, false}, {"tail", [][]byte{append(bytes.Clone(b), 0)}, false}, {"unrequested", [][]byte{common.FromHex("0xdf80018252089400000000000000000000000000000000000000008080800101")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (TxResponse{Items: tc.items}).Decode(q)
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
	q.Budget = uint32(len(b) - 1)
	if _, err := (TxResponse{Items: [][]byte{b}}).Decode(q); err == nil {
		t.Fatal("over budget")
	}
}

func TestAuctionRefVector(t *testing.T) {
	v, err := jsonfile.Read[struct {
		Active struct {
			Height, Round      uint64
			Auction, Selection common.Hash
			RecoveryRoot       common.Hash
			SSZ, InventorySSZ  string
		}
	}]("../spec/testvectors/public-wire.json")
	if err != nil {
		t.Fatal(err)
	}
	expected := AuctionRef{Height: v.Active.Height, Auction: v.Active.Auction, Selection: v.Active.Selection, Round: v.Active.Round}
	raw, err := protocol.MarshalSSZ(&expected)
	if err != nil || !bytes.Equal(raw, common.FromHex(v.Active.SSZ)) {
		t.Fatal("auction reference differs from wire vector", err)
	}
	inventory, err := protocol.MarshalSSZ(&ActiveAuctionInventory{RecoveryRoot: v.Active.RecoveryRoot, Refs: []AuctionRef{expected}})
	if err != nil || !bytes.Equal(inventory, common.FromHex(v.Active.InventorySSZ)) {
		t.Fatal("auction inventory differs from root, offset and reference layout", err)
	}
}

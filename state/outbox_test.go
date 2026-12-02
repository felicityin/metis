package state

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/metisl2/metis/protocol"
)

func TestOutboxStateVectors(t *testing.T) {
	data, err := os.ReadFile("../spec/testvectors/outbox-state.json")
	must(t, err)
	var vector struct {
		Network, Path, Absent string
		Cases                 []struct {
			Identity, Root, TreeRoot string
			Count                    uint64
		}
	}
	must(t, json.Unmarshal(data, &vector))
	network := protocol.NetworkInstanceID(unhex(t, vector.Network))
	s := BidState{Tree: *New(network)}
	must(t, s.CommitOutbox(protocol.OutboxCheckpoint{}))
	root := s.Tree.Root()
	equalHex(t, root[:], vector.Absent)
	for _, v := range vector.Cases {
		checkpoint := protocol.OutboxCheckpoint{Present: true, Identity: common.HexToHash(v.Identity), Root: common.HexToHash(v.Root), Count: v.Count}
		must(t, s.CommitOutbox(checkpoint))
		root = s.Tree.Root()
		equalHex(t, root[:], v.TreeRoot)
		if s.Tree.leafAt(protocol.Hash(unhex(t, vector.Path))) == nil {
			t.Fatal("checkpoint missing at fixed key")
		}
	}
}

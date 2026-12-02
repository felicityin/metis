package node

import (
	"encoding/json"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/metisl2/metis/storage"
)

type VerifiedArchive struct {
	Peer   peer.ID
	Cursor ArchiveCursor
}

type WitnessPruneProgress struct {
	Genesis  common.Hash
	Through  uint64
	Archives [2]VerifiedArchive
}

func (n *History) WitnessPruneProgress() (WitnessPruneProgress, error) {
	p := WitnessPruneProgress{Genesis: n.image.Commitments.GenesisBlockID}
	data, err := storage.ReadWitnessPruneProgress(n.cl)
	if err != nil || data == nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	if p.Genesis != n.image.Commitments.GenesisBlockID {
		return p, fmt.Errorf("witness pruning progress belongs to another Genesis")
	}
	return p, nil
}

func (n *Node) PruneVerifiedWitnesses(from, to uint64, progress WitnessPruneProgress) error {
	if from == 0 || to < from || to > n.head.H || n.halted || from < n.Records().FirstRecord() {
		return fmt.Errorf("cannot prune requested history")
	}
	if progress.Genesis != n.image.Commitments.GenesisBlockID ||
		progress.Archives[0].Peer == "" || progress.Archives[0].Peer == progress.Archives[1].Peer ||
		progress.Archives[0].Cursor.Head.H < to || progress.Archives[1].Cursor.Head.H < to {
		return fmt.Errorf("both Archives must cover the witness range")
	}
	// Manual pruning can leave holes. When this deletion closes a hole,
	// include later Witnesses that both Archives cover and are already absent.
	limit := min(progress.Archives[0].Cursor.Head.H, progress.Archives[1].Cursor.Head.H)
	for h := max(n.Records().FirstRecord(), progress.Through+1); h <= limit; h++ {
		if h >= from && h <= to {
			h = to
		} else {
			has, err := n.Records().HasWitness(h)
			if err != nil {
				return err
			}
			if has {
				break
			}
		}
		progress.Through = h
	}
	data, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	return storage.PruneWitnesses(n.cl, from, to, data)
}

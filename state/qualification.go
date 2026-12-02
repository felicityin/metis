package state

import (
	"encoding/hex"
	"errors"

	"github.com/metisl2/metis/protocol"
)

type QualificationMember struct {
	Bond
	Discipline
}
type QualificationStatement struct {
	Network                                   protocol.NetworkInstanceID
	PreRoot, PostRoot                         ConsensusStateRoot
	MemberCount, BondWrites, DisciplineWrites int
}
type QualificationWitness struct {
	MinBond, MaxBid uint64
	Members         []QualificationMember
	Bitmap, Helpers string
}
type QualificationInterval struct {
	Public  QualificationStatement
	Witness QualificationWitness
}

// QualificationInterval opens the authenticated member count, threshold and
// every permanent index. The resulting root precedes any outcome-specific work.
func (parent BidState) QualificationInterval() (*QualificationInterval, error) {
	parent.Tree.Track()
	next, err := parent.beginHeight()
	if err != nil {
		return nil, err
	}
	public := QualificationStatement{Network: parent.Tree.network, PreRoot: parent.Tree.Root(), PostRoot: next.Tree.Root(), MemberCount: len(parent.Members)}
	witness := QualificationWitness{MinBond: parent.MinBond, MaxBid: parent.MaxBid}
	paths := accessSet{}
	open := func(ns uint16, key []byte) {
		paths[hash(keyDomain, parent.Tree.network[:], le16(ns), key)] = struct{}{}
	}
	open(AuctionNamespace, nil)
	open(LastIndexNamespace, nil)
	for i := uint64(1); i <= uint64(len(parent.Members)); i++ {
		m := parent.Members[i]
		witness.Members = append(witness.Members, QualificationMember{m.Bond, m.Discipline})
		open(SequencerBondNamespace, indexKey(i))
		open(DisciplineNamespace, indexKey(i))
		if next.Members[i].Bond != m.Bond {
			public.BondWrites++
		}
		if next.Members[i].Discipline != m.Discipline {
			public.DisciplineWrites++
		}
	}
	if len(next.Tree.access) != public.BondWrites+public.DisciplineWrites {
		return nil, errors.New("qualification wrote unrelated paths")
	}
	f := parent.Tree.frontier(paths)
	witness.Bitmap = hex.EncodeToString(f.Bitmap)
	witness.Helpers = hex.EncodeToString(f.Helpers)
	return &QualificationInterval{public, witness}, nil
}

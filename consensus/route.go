package consensus

import (
	"bytes"
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/protocol"
	rolesigner "github.com/metisl2/metis/signer"
)

const (
	roleSignatureProfile = 1
	maxRolePeerBytes     = 64
)

// Index zero denotes the single Validator. Sequencer indices start at one.
type RouteAuthority struct {
	ConsensusGenesis, ExecutionGenesis common.Hash
	Instance                           common.Hash
	Head                               protocol.Head
	Operators                          map[uint64][33]byte
}

// RouteAuthority derives live transport rights from the installed member state.
func (n Round) RouteAuthority(halted bool) RouteAuthority {
	a := RouteAuthority{ConsensusGenesis: n.Image.Commitments.GenesisBlockID, ExecutionGenesis: n.Image.Commitments.ExecutionBlockHash, Instance: n.Image.ConsensusProfile().Instance, Head: n.Head}
	if halted {
		return a
	}
	a.Operators = map[uint64][33]byte{0: n.Native.ValidatorKey}
	for index, m := range n.Native.Members {
		if m.Permission && !m.Exiting && !m.Exited {
			a.Operators[index] = m.Key
		}
	}
	return a
}

// AllowsRegisteredRoute checks the current operator and lifetime of a previously verified route.
func (a RouteAuthority) AllowsRegisteredRoute(r *protocol.RolePeerRecord, now uint64) bool {
	key, ok := a.Operators[r.Index]
	return ok && key == r.Operator && r.Issued <= now && now < r.Expires
}

func (a RouteAuthority) check(r *protocol.RolePeerRecord, peer []byte, now uint64) error {
	if !a.AllowsRegisteredRoute(r, now) || r.Instance != a.Instance || r.SignatureProfile != roleSignatureProfile || r.Role != protocol.RouteRole(r.Index) || len(peer) == 0 || len(peer) > maxRolePeerBytes || !bytes.Equal(r.Peer, peer) || r.Expires-r.Issued > protocol.RouteLifetimeSeconds {
		return errors.New("unauthorized role route")
	}
	return nil
}

func (a RouteAuthority) VerifyValidator(route protocol.SignedRoute, peer []byte, now uint64) error {
	if route.Record.Index != 0 {
		return errors.New("validator route required")
	}
	return a.VerifyRoute(route, peer, now)
}

func (a RouteAuthority) VerifyRoute(s protocol.SignedRoute, peer []byte, now uint64) error {
	if err := a.check(&s.Record, peer, now); err != nil {
		return err
	}
	d, err := s.Record.SigningDigest()
	if err != nil {
		return err
	}
	pub, err := crypto.SigToPub(d[:], s.Signature[:])
	if err != nil || !bytes.Equal(crypto.CompressPubkey(pub), s.Record.Operator[:]) || !crypto.VerifySignature(s.Record.Operator[:], d[:], s.Signature[:64]) {
		return errors.New("invalid role routing signature")
	}
	return nil
}

var ErrRouteSignerUnauthorized = errors.New("route signer differs from authorized operator")

func (a RouteAuthority) Sign(ctx context.Context, s *rolesigner.Signer, index uint64, peer []byte, now uint64) (protocol.SignedRoute, error) {
	key := [33]byte(s.PublicKey())
	if permitted, ok := a.Operators[index]; !ok || permitted != key {
		return protocol.SignedRoute{}, ErrRouteSignerUnauthorized
	}
	return SignPeerRecord(ctx, s, a.Instance, index, peer, now)
}

// SignPeerRecord binds a transport identity for presentation to a receiver.
// Historical publication is authorized against the receiver's installed parent.
func SignPeerRecord(ctx context.Context, s *rolesigner.Signer, instance common.Hash, index uint64, peer []byte, now uint64) (protocol.SignedRoute, error) {
	r := protocol.RolePeerRecord{Instance: instance, Role: protocol.RouteRole(index), Index: index, Operator: [33]byte(s.PublicKey()), SignatureProfile: roleSignatureProfile, Peer: bytes.Clone(peer), Issued: now, Expires: now + protocol.RouteLifetimeSeconds}
	if len(peer) == 0 || len(peer) > maxRolePeerBytes || r.Expires <= now {
		return protocol.SignedRoute{}, errors.New("invalid peer record")
	}
	return s.SignPeerRecord(ctx, r)
}

// VerifyRecoveryRequest checks the historical parties to the installed decision.
func VerifyRecoveryRequest(r *protocol.Record, req protocol.RecoveryRequest, peer []byte, now uint64) error {
	selected, err := r.SignedSelection().SelectionID()
	if err != nil || req.Selection != selected || req.Auction != r.Selection.AuctionID {
		return errors.New("different historical responsibility")
	}
	index := req.Route.Record.Index
	var historical protocol.SignDigest
	var sig [65]byte
	switch index {
	case 0:
		historical, err = protocol.SigningDigest(protocol.OpenSigning, &r.Open)
		sig = r.OpenSignature
	case r.Bid.SequencerIndex:
		historical, err = protocol.SigningDigest(protocol.BidSigning, &r.Bid)
		sig = r.BidSignature
	default:
		return errors.New("not a party to this selection")
	}
	if err != nil {
		return err
	}
	key, err := crypto.SigToPub(historical[:], sig[:])
	if err != nil {
		return err
	}
	a := RouteAuthority{Instance: r.Open.Instance, Operators: map[uint64][33]byte{index: [33]byte(crypto.CompressPubkey(key))}}
	return a.VerifyRoute(req.Route, peer, now)
}

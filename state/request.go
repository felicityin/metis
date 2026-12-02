package state

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/protocol"
)

const (
	HubConsumptionNamespace uint16 = 14
	MaxDurationSeconds             = math.MaxInt64
)

type RequestContext struct {
	Instance                      [32]byte
	Hub                           common.Address
	Height, ExecutionHeight, Time uint64
	Parent                        *BidState
}

// EndNormal follows the EVM withdrawal and export phases. The bid and maturity
// use the still-frozen parent parameters before any queued update is accepted.
func (s *BidState) EndNormal(c RequestContext, index, amount uint64, requests []protocol.HubRequest) ([]bool, error) {
	if err := s.award(index, amount); err != nil {
		return nil, err
	}
	if err := s.matureParent(c.Time, c.ExecutionHeight); err != nil {
		return nil, err
	}
	return s.consumeRequests(c, requests)
}
func (s *BidState) consumeRequests(c RequestContext, requests []protocol.HubRequest) ([]bool, error) {
	var handedOver [protocol.MaxSequencers + 1]bool
	outcomes := make([]bool, len(requests))
	for i, r := range requests {
		if s.ConsumedSequence == math.MaxUint64 || r.Sequence != s.ConsumedSequence+1 {
			return nil, errors.New("hub request sequence mismatch")
		}
		if r.Instance != c.Instance || r.EnqueuedHeight == 0 || r.EnqueuedHeight > c.Height {
			return nil, errors.New("hub request domain or enqueue height mismatch")
		}
		d := domain("METIS_HUB_REQUEST")
		id := crypto.Keccak256Hash(d[:], r.Instance[:], c.Hub[:], indexKey(r.Sequence))
		rec := RequestRecord{ID: id, Sequence: r.Sequence, Entity: r.Entity, Amount: r.GweiAmount, Kind: r.Kind, Applicant: Address(r.Applicant), Recipient: Address(r.Recipient)}
		accepted, err := s.applyRequest(c, r, &rec, r.Entity <= protocol.MaxSequencers && handedOver[r.Entity])
		if err != nil {
			return nil, err
		}
		rec.recordOutcome(c, accepted)
		if accepted && r.Kind == protocol.AcceptOwner {
			handedOver[r.Entity] = true
		}
		s.ConsumedSequence = r.Sequence
		if err := storeItem(&s.Tree, RequestRecordNamespace, r.Sequence, &rec); err != nil {
			return nil, err
		}
		outcomes[i] = accepted
	}
	if len(requests) > 0 {
		if err := s.commitConfig(); err != nil {
			return nil, err
		}
		if err := putValue(&s.Tree, CustodyNamespace, nil, &s.Custody); err != nil {
			return nil, err
		}
	}
	return outcomes, s.CommitLedger()
}

func (r *RequestRecord) recordOutcome(c RequestContext, accepted bool) {
	if !accepted {
		r.Status = Rejected
		return
	}
	switch r.Kind {
	case protocol.WithdrawPrincipal, protocol.ClaimBid, protocol.ClaimReward:
		r.Status = Reserved
		r.AcceptedHeight, r.AcceptedTime = c.Height, c.Time
	default:
		r.Status = Accepted
	}
}

func (s *BidState) applyRequest(c RequestContext, r protocol.HubRequest, rec *RequestRecord, transferred bool) (bool, error) {
	m, exists := s.Members[r.Entity]
	parent, parentExists := c.Parent.Members[r.Entity]
	owner := !transferred && parentExists && parent.Owner == Address(r.Applicant) && m.Owner == parent.Owner
	switch r.Kind {
	case protocol.FundRewards:
		if r.Entity != 0 || r.GweiAmount == 0 || r.GweiAmount > math.MaxUint64-s.Custody.RewardPoolGwei {
			return false, nil
		}
		s.Custody.RewardPoolGwei += r.GweiAmount
		return true, nil
	case protocol.TopUp:
		if !parentExists || m.Exiting || m.CreationHeight >= r.EnqueuedHeight || r.GweiAmount == 0 || r.GweiAmount > math.MaxUint64-s.Custody.BondGwei {
			return false, nil
		}
		m.ActiveGwei += r.GweiAmount
		m.Qualify(c.Parent.MinBond)
		s.Custody.BondGwei += r.GweiAmount
	case protocol.CreateSequencer:
		if len(s.Members) >= protocol.MaxSequencers || !validOperator(c, r) || s.keyInUse(r.Operator, 0) || r.Beneficiary == (common.Address{}) || r.GweiAmount == 0 || r.GweiAmount > math.MaxUint64-s.Custody.BondGwei {
			return false, nil
		}
		r.Entity = uint64(len(s.Members) + 1)
		rec.Entity = r.Entity
		m = Member{Key: [33]byte(r.Operator), Owner: Address(r.Applicant), Beneficiary: Address(r.Beneficiary), CreationHeight: c.Height, ActiveGwei: r.GweiAmount}
		m.Qualify(c.Parent.MinBond)
		s.Custody.BondGwei += r.GweiAmount
	case protocol.WithdrawPrincipal, protocol.ClaimBid, protocol.ClaimReward:
		return s.reserveRequest(r, rec, c.Time, c.ExecutionHeight, c.Parent.Delay, c.Parent.MinBond, owner)
	case protocol.SetParameters:
		return s.parameters(r.Entity, r.Values), nil
	case protocol.AppointValidator:
		if !validOperator(c, r) || r.Recipient == (common.Address{}) {
			return false, nil
		}
		s.ValidatorKey = [33]byte(r.Operator)
		s.Validator = Address(r.Recipient)
		return true, nil
	default:
		if !exists || !applyRole(c, r, &m, parent, owner, s) {
			return false, nil
		}
	}
	s.Members[r.Entity] = m
	return true, s.putMember(r.Entity, m)
}

func applyRole(c RequestContext, r protocol.HubRequest, m *Member, parent Member, owner bool, s *BidState) bool {
	switch r.Kind {
	case protocol.Exit:
		if !owner || m.Exiting {
			return false
		}
		m.Exiting = true
		m.Qualify(c.Parent.MinBond)
	case protocol.ApproveSequencer, protocol.RevokeSequencer:
		if m.Exiting {
			return false
		}
		m.Permission = r.Kind == protocol.ApproveSequencer
	case protocol.RestoreSequencer:
		if m.Exiting || !m.SlashRestricted {
			return false
		}
		m.SlashRestricted = false
	case protocol.SetSequencerKey:
		if !owner || m.Exiting || !validOperator(c, r) || s.keyInUse(r.Operator, r.Entity) {
			return false
		}
		m.Key = [33]byte(r.Operator)
	case protocol.ConfigurePayout:
		if !owner || m.Exiting || r.Recipient == (common.Address{}) {
			return false
		}
		m.Beneficiary = Address(r.Recipient)
	case protocol.NominateOwner, protocol.AcceptOwner:
		return transferOwner(r, m, parent, owner)
	default:
		return false
	}
	return true
}

func transferOwner(r protocol.HubRequest, m *Member, parent Member, owner bool) bool {
	switch r.Kind {
	case protocol.NominateOwner:
		if !owner || m.Exiting {
			return false
		}
		m.Nomination = Nomination{}
		if r.Recipient != (common.Address{}) {
			m.Nomination = Nomination{Address(r.Recipient), r.Sequence}
		}
	case protocol.AcceptOwner:
		if m.Exiting || parent.Nominee == (Address{}) || parent.Nomination != m.Nomination || parent.Nominee != Address(r.Applicant) || r.Values[0] != parent.RequestSequence {
			return false
		}
		m.Owner = m.Nominee
		m.Nomination = Nomination{}
	}
	return true
}

func (s *BidState) keyInUse(key []byte, except uint64) bool {
	for i, m := range s.Members {
		if i != except && bytes.Equal(key, m.Key[:]) {
			return true
		}
	}
	return false
}

// OperatorProofDigest binds the new key and the exact authorized operation.
// A depositor signs before the Hub assigns a sequence or height.
func OperatorProofDigest(hub common.Address, r protocol.HubRequest) common.Hash {
	d := domain("METIS_OPERATOR_POP")
	return crypto.Keccak256Hash(d[:], r.Instance[:], hub[:], r.Schema[:], []byte{r.Kind}, binary.LittleEndian.AppendUint64(nil, r.Entity), r.Applicant[:], r.Recipient[:], r.Beneficiary[:], indexKey(r.GweiAmount), r.Operator)
}
func validOperator(c RequestContext, r protocol.HubRequest) bool {
	if len(r.Operator) != 33 || len(r.ProofOfPossession) != 65 || r.ProofOfPossession[64] > 1 {
		return false
	}
	hash := OperatorProofDigest(c.Hub, r)
	key, err := crypto.SigToPub(hash[:], r.ProofOfPossession)
	return err == nil && crypto.VerifySignature(r.Operator, hash[:], r.ProofOfPossession[:64]) && bytes.Equal(crypto.CompressPubkey(key), r.Operator)
}

func (s *BidState) parameters(family uint64, v [5]uint64) bool {
	switch family {
	case 1:
		p := protocol.DAParameters{BlobWeight: v[0], ExecutionWeight: v[1], Rate: v[2], Minimum: v[3], Maximum: v[4]}
		if p.Rate == 0 || p.BlobWeight|p.ExecutionWeight == 0 || p.Minimum > p.Maximum {
			return false
		}
		s.DA = p
	case 2:
		if v[0] == 0 || v[1] == 0 || v[2] > v[0] || v[3] != 0 || v[4] != 0 {
			return false
		}
		s.MinBond, s.MaxBid, s.SlashGwei = v[0], v[1], v[2]
	case 3:
		if v[1] > MaxDurationSeconds || v[2] > MaxDurationSeconds || v[3] != 0 || v[4] != 0 {
			return false
		}
		s.FixedReward, s.JailSeconds, s.Delay = v[0], v[1], v[2]
	default:
		return false
	}
	return true
}

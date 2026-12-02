package state

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/holiman/uint256"

	"github.com/metisl2/metis/protocol"
)

type digest = protocol.Hash
type ConsensusStateRoot digest
type Address [20]byte
type Kind uint16

const (
	rewardValueBytes                = 2 * (256 / 8) // Two SSZ uint256 fields.
	ValidatorBidClaimable    Kind   = 1
	SequencerRewardClaimable Kind   = 2
	rewardSchema             uint16 = 1
)

// Indexed by the validated namespace. Leaf type IDs have their own allocation.
var rewardValueType = [...]uint16{
	ValidatorBidClaimable:    1,
	SequencerRewardClaimable: 2,
}

type RewardKey struct {
	Kind        Kind
	Index       uint64
	Beneficiary Address
}
type Reward struct{ Total, Reserved uint256.Int }

func le16(i uint16) []byte           { return binary.LittleEndian.AppendUint16(nil, i) }
func domain(label string) (d digest) { copy(d[:], label); return }

var (
	keyDomain   = domain("METIS_STATE_KEY")
	leafDomain  = domain("METIS_STATE_LEAF")
	nodeDomain  = domain("METIS_STATE_NODE")
	emptyDomain = domain("METIS_STATE_EMPTY")
)

func hash(d digest, fields ...[]byte) digest {
	return protocol.Keccak256(bytes.Join(append([][]byte{d[:]}, fields...), nil))
}

// Path derives the authenticated key of a historical reward claim.
func (k RewardKey) Path(network protocol.NetworkInstanceID) (digest, error) {
	var id []byte
	switch k.Kind {
	case ValidatorBidClaimable:
		if k.Index != 0 {
			return digest{}, errors.New("validator key has index")
		}
	case SequencerRewardClaimable:
		if k.Index == 0 {
			return digest{}, errors.New("reserved sequencer index")
		}
		id = binary.LittleEndian.AppendUint64(nil, k.Index)
	default:
		return digest{}, errors.New("unknown reward namespace")
	}
	return hash(keyDomain, network[:], le16(uint16(k.Kind)), append(id, k.Beneficiary[:]...)), nil
}
func (v Reward) bytes() []byte {
	// Fixed-width uint256 marshaling always succeeds.
	buf, _ := v.Total.MarshalSSZAppend(make([]byte, 0, rewardValueBytes))
	buf, _ = v.Reserved.MarshalSSZAppend(buf)
	return buf
}
func decodeReward(buf []byte) (Reward, error) {
	var v Reward
	width := v.Total.SizeSSZ()
	if err := v.Total.UnmarshalSSZ(buf[:width]); err != nil {
		return v, err
	}
	if err := v.Reserved.UnmarshalSSZ(buf[width:]); err != nil {
		return v, err
	}
	if v.Total.Lt(&v.Reserved) {
		return Reward{}, errors.New("reserved exceeds total")
	}
	return v, nil
}
func leaf(path digest, kind Kind, v Reward) digest {
	root := sha256.Sum256(v.bytes())
	return hash(leafDomain, path[:], le16(rewardValueType[kind]), le16(rewardSchema), root[:])
}

type Action string

const (
	Read    Action = "read"
	Credit  Action = "credit"
	Reserve Action = "reserve"
	Pay     Action = "pay"
	Delete  Action = "delete"
)

type Operation struct {
	Key    RewardKey
	Action Action
	Amount uint256.Int
}

func (o Operation) apply(v *Reward) (*Reward, error) {
	var next Reward
	if v != nil {
		next = *v
	}
	switch o.Action {
	case Read, Delete:
		if !o.Amount.IsZero() {
			return nil, errors.New("unexpected amount")
		}
		if o.Action == Read {
			return v, nil
		}
		if !next.Total.IsZero() {
			return nil, errors.New("outstanding reward cannot be deleted")
		}
		return nil, nil
	case Credit:
		if _, overflow := next.Total.AddOverflow(&next.Total, &o.Amount); overflow {
			return nil, errors.New("reward total overflow")
		}
	case Reserve:
		if o.Amount.IsZero() {
			return nil, errors.New("zero reservation")
		}
		if _, overflow := next.Reserved.AddOverflow(&next.Reserved, &o.Amount); overflow || next.Total.Lt(&next.Reserved) {
			return nil, errors.New("insufficient available reward")
		}
	case Pay:
		if o.Amount.IsZero() || next.Reserved.Lt(&o.Amount) {
			return nil, errors.New("insufficient reservation")
		}
		next.Reserved.Sub(&next.Reserved, &o.Amount)
		next.Total.Sub(&next.Total, &o.Amount)
	default:
		return nil, errors.New("unknown reward operation")
	}
	return &next, nil
}

package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

type Head struct {
	H, E, Time                                           uint64
	BlockID, ConsensusRoot, ExecutionHash, ExecutionRoot common.Hash
}

type Open struct {
	Instance, ProtocolProfile, ExecutionProfile                                                    common.Hash
	Parent                                                                                         Head
	Height, Attempt, OpenTime, ExecutionTime, BidDeadline, SelectionDeadline, RevealWindow, Pacing uint64
	PublicationPlan, HeightContext                                                                 common.Hash
	MaxCandidateBytes                                                                              uint64
}

type Input struct {
	Coinbase common.Address
	Random   common.Hash
	BidGwei  uint64
	// Each element is an EIP-2718 signed transaction in canonical binary form.
	Transactions [][]byte `ssz-max:"1024,1048576"`
}
type Bid struct {
	AuctionID              common.Hash
	SequencerIndex, Amount uint64
	Payload                Hash
	ExecutionHash          common.Hash
}
type Selection struct {
	AuctionID, BidSetRoot, WinningBid common.Hash
	SignedTime, RevealDeadline        uint64
}
type ResultBody struct {
	OpenRoot, BidSetRoot, SelectionRoot, Payload, ExecutionHash common.Hash
	DAGasPrice                                                  uint64
	Predicate                                                   uint8
	Recovery                                                    DecisionRecovery
}
type ResultHeader struct {
	Instance, ProtocolProfile, ExecutionProfile                                 common.Hash
	Kind                                                                        uint8
	Height, Slot, ExecutionHeight, Time                                         uint64
	ParentID, ParentRoot, ConsensusRoot, ExecutionRoot, ExecutionHash, BodyRoot common.Hash
}

// SignedHeader is the installed result announcement shared by range and gossip.
type SignedHeader struct {
	Header    ResultHeader
	Signature [65]byte
}
type Record struct {
	Open               Open
	OpenSignature      [65]byte
	Descriptor         ObjectDescriptor
	Bid                Bid
	BidSignature       [65]byte
	OtherBids          []SignedBid `ssz-max:"15"`
	Selection          Selection
	SelectionSignature [65]byte
	OriginalInput      []byte `ssz-max:"1048576"`
	Body               ResultBody
	Header             ResultHeader
	Signature          [65]byte
}

type SignedBid struct {
	Bid        Bid
	Signature  [65]byte
	Descriptor ObjectDescriptor
}
type BidSet struct {
	Entries []SignedBid `ssz-max:"16"`
}
type SignedOpen struct {
	Open      Open
	Signature [65]byte
}
type SignedSelection struct {
	Selection Selection
	Signature [65]byte
}

// DeliveryAuthorization is the winner's original signed selection and recovery notice.
type DeliveryAuthorization struct {
	Selected SignedSelection
	Recovery DecisionRecovery
}

// SelectionID commits to the selection and its original validator signature.
func (s SignedSelection) SelectionID() (common.Hash, error) { return HashTreeRoot(&s) }

func (r *Record) SignedSelection() SignedSelection {
	return SignedSelection{Selection: r.Selection, Signature: r.SelectionSignature}
}

// PublicAuction contains only objects authorized for publication at this stage.
// The signed parent identifies the previous plan input in the installed state.
type PublicAuction struct {
	Open               Open
	OpenSignature      [65]byte
	Plan               []byte      `ssz-max:"1024"`
	Bids               []SignedBid `ssz-max:"16"`
	Selection          Selection
	SelectionSignature [65]byte
	Recovery           DecisionRecovery
}

// PublicAuction projects the signed record to its public snapshot.
func (r *Record) PublicAuction(plan []byte) PublicAuction {
	a := PublicAuction{Open: r.Open, OpenSignature: r.OpenSignature, Plan: plan}
	if r.Selection != (Selection{}) {
		a.Selection, a.SelectionSignature, a.Recovery = r.Selection, r.SelectionSignature, r.Body.Recovery
		a.Bids = append([]SignedBid{{r.Bid, r.BidSignature, r.Descriptor}}, r.OtherBids...)
	}
	return a
}

func (a *PublicAuction) Identities() (auction, selection common.Hash, err error) {
	auction, err = a.Open.AuctionID()
	if err == nil && len(a.Bids) > 0 {
		selection, err = (SignedSelection{a.Selection, a.SelectionSignature}).SelectionID()
	}
	return
}

func domainID(name string, data []byte) common.Hash {
	d := objectDomain(name)
	return crypto.Keccak256Hash(d[:], data)
}
func (o *Open) AuctionID() (common.Hash, error) {
	data, err := MarshalSSZ(o)
	if err != nil {
		return common.Hash{}, err
	}
	build := domainID("METIS_BUILD_CONTEXT", data)
	buf := append([]byte{}, o.Instance[:]...)
	buf = binary.LittleEndian.AppendUint64(buf, o.Height)
	buf = append(buf, o.Parent.BlockID[:]...)
	buf = binary.LittleEndian.AppendUint64(buf, o.Attempt)
	return domainID("METIS_AUCTION_ID", append(buf, build[:]...)), nil
}

const MaxRecordBytes = 2 << 20

func DecodeRecord(data []byte) (*Record, error) {
	if len(data) > MaxRecordBytes {
		return nil, errors.New("record exceeds development limit")
	}
	var r Record
	if err := UnmarshalSSZ(&r, data); err != nil {
		return nil, err
	}
	canonical, err := MarshalSSZ(&r)
	if err != nil || !bytes.Equal(canonical, data) {
		return nil, errors.New("noncanonical replay record")
	}
	return &r, nil
}

func HeightContext(parent Head, protocolProfile, executionProfile common.Hash) (common.Hash, error) {
	contextBytes, err := MarshalSSZ(&struct {
		Parent             Head
		Profile, Execution common.Hash
	}{parent, protocolProfile, executionProfile})
	if err != nil {
		return common.Hash{}, err
	}
	return domainID("METIS_HEIGHT_CONTEXT", contextBytes), nil
}

func RecoveryParametersID(lead, window uint64) Hash {
	params := binary.LittleEndian.AppendUint64(nil, lead)
	params = binary.LittleEndian.AppendUint64(params, window)
	return Hash(domainID("METIS_RECOVERY_PARAMETERS", params))
}

const FirstAttempt = 1

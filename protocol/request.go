package protocol

import (
	"bytes"
	"errors"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

const (
	MaxSequencers    = 16
	MaxRequestPrefix = 16
	// ABI tuple head (17 words), outer offset, and two bounded byte tails.
	maxHubItemBytes        = (17 + 1 + 4 + 3) * 32
	MaxHubPrefixBytes      = 64 + MaxRequestPrefix*(64+maxHubItemBytes)
	HubRequestType    byte = 0x70
)

type RequestKind = uint8

const (
	TopUp RequestKind = iota
	FundRewards
	WithdrawPrincipal
	ClaimBid
	ClaimReward
	Exit
	SetParameters
	AppointValidator
	CreateSequencer
	ApproveSequencer
	RevokeSequencer
	ConfigurePayout
	SetSequencerKey
	NominateOwner
	AcceptOwner
	RestoreSequencer
)

type HubRequest struct {
	Schema, Instance           [32]byte
	ProofOfPossession          []byte
	Sequence                   uint64
	Kind                       RequestKind
	Entity                     uint64
	Applicant, Recipient       common.Address
	GweiAmount, EnqueuedHeight uint64
	Values                     [5]uint64
	Beneficiary                common.Address
	Operator                   []byte
}

var RequestSchema = func() (schema [32]byte) { copy(schema[:], "METIS_REQUEST_CURRENT"); return }()

var InitialRequestSchema = func() (schema [32]byte) { copy(schema[:], "METIS_REQUEST_INITIAL"); return }()
var prefixArgs = abi.Arguments{{Type: abiType("bytes[]", nil)}}
var requestArgs = abi.Arguments{{Type: abiType("tuple", []abi.ArgumentMarshaling{
	{Name: "schema", Type: "bytes32"}, {Name: "instance", Type: "bytes32"}, {Name: "proofOfPossession", Type: "bytes"},
	{Name: "sequence", Type: "uint64"}, {Name: "kind", Type: "uint8"}, {Name: "entity", Type: "uint64"},
	{Name: "applicant", Type: "address"}, {Name: "recipient", Type: "address"}, {Name: "gweiAmount", Type: "uint64"},
	{Name: "enqueuedHeight", Type: "uint64"}, {Name: "values", Type: "uint64[5]"}, {Name: "beneficiary", Type: "address"}, {Name: "operator", Type: "bytes"},
})}}

func abiType(name string, fields []abi.ArgumentMarshaling) abi.Type {
	t, err := abi.NewType(name, "", fields)
	if err != nil {
		panic(err)
	}
	return t
}

// DecodeRequestPrefix validates the ABI framing, including offsets and padding,
// and checks the item schema at its enqueue height. A zero activation uses the
// current schema from Genesis.
func DecodeRequestPrefix(data []byte, currentSchemaFrom uint64) ([]HubRequest, error) {
	if len(data) > MaxHubPrefixBytes {
		return nil, errors.New("hub output exceeds byte budget")
	}
	values, err := prefixArgs.Unpack(data)
	if err != nil {
		return nil, err
	}
	raw := values[0].([][]byte)
	if len(raw) > MaxRequestPrefix {
		return nil, errors.New("oversized Hub prefix")
	}
	canonical, err := prefixArgs.Pack(raw)
	if err != nil || !bytes.Equal(data, canonical) {
		return nil, errors.New("noncanonical Hub prefix")
	}
	out := make([]HubRequest, len(raw))
	for i, item := range raw {
		out[i], err = decodeHubItem(item, currentSchemaFrom)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// The historical ABI encoded its fields directly; the current ABI wraps the tuple.
func decodeHubItem(item []byte, currentSchemaFrom uint64) (HubRequest, error) {
	if len(item) < 32 || len(item) > maxHubItemBytes {
		return HubRequest{}, errors.New("invalid Hub item length")
	}
	initial := bytes.Equal(item[:32], InitialRequestSchema[:])
	payload := item
	if initial {
		var offset [32]byte
		offset[31] = 32
		payload = append(offset[:], item...)
	}
	fields, err := requestArgs.Unpack(payload)
	if err != nil {
		return HubRequest{}, err
	}
	r := abi.ConvertType(fields[0], new(HubRequest)).(*HubRequest)
	canonical, err := requestArgs.Pack(*r)
	if err != nil || !bytes.Equal(canonical, payload) || (initial && r.Schema != InitialRequestSchema || !initial && r.Schema != RequestSchema) || r.Kind > RestoreSequencer {
		return HubRequest{}, errors.New("unsupported or noncanonical Hub request")
	}
	if initial != (r.EnqueuedHeight < currentSchemaFrom) {
		return HubRequest{}, errors.New("request Schema differs from enqueue profile")
	}
	return *r, nil
}

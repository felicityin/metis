package consensus

import (
	"errors"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/metisl2/metis/protocol"
)

// ErrInvalidSignedHeader identifies invalid remote data for public peer scoring.
var ErrInvalidSignedHeader = errors.New("invalid signed header")

// CheckReceiptTime applies the live PBTS window before first propagation.
func CheckReceiptTime(stamped, received uint64) error {
	const precisionSeconds = 1
	const maxMessageDelaySeconds = 2
	if (received < stamped && stamped-received > precisionSeconds) || (received > stamped && received-stamped > maxMessageDelaySeconds+precisionSeconds) {
		return errors.New("result outside PBTS receipt window")
	}
	return nil
}

// VerifyNextHeader authenticates a live announcement against the installed parent.
func (n Round) VerifyNextHeader(h protocol.SignedHeader) error {
	if h.Header.Instance != n.Image.ConsensusProfile().Instance || h.Header.Height != n.Head.H+1 || h.Header.ParentID != n.Head.BlockID {
		return errors.Join(ErrInvalidSignedHeader, errors.New("header outside current parent"))
	}
	if err := protocol.VerifySignature(protocol.ResultSigning, &h.Header, h.Signature, n.Native.ValidatorKey[:]); err != nil {
		return errors.Join(ErrInvalidSignedHeader, err)
	}
	return nil
}

// HeaderConflict authenticates a second, distinct header at the same height
// against the signing key recovered from trusted installed or pending history.
func HeaderConflict(prior, incoming protocol.SignedHeader) (bool, error) {
	a, b := &prior.Header, &incoming.Header
	if *a == *b || a.Height != b.Height || a.Instance != b.Instance {
		return false, nil
	}
	d, err := protocol.SigningDigest(protocol.ResultSigning, a)
	if err != nil {
		return false, err
	}
	key, err := crypto.SigToPub(d[:], prior.Signature[:])
	if err != nil {
		return false, err
	}
	if err := protocol.VerifySignature(protocol.ResultSigning, b, incoming.Signature, crypto.CompressPubkey(key)); err != nil {
		return false, errors.Join(ErrInvalidSignedHeader, err)
	}
	return true, nil
}

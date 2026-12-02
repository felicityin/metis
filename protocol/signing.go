package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/crypto"
)

var ErrInvalidSignatureValues = errors.New("invalid signature values")

type SigningPurpose uint8

const (
	OpenSigning SigningPurpose = iota + 1
	BidSigning
	SelectionSigning
	ResultSigning
	NoticeSigning
)

var signingDomains = [...]string{"", "METIS_OPEN_SIGN", "METIS_BID_SIGN", "METIS_SELECTION_SIGN", "METIS_BLOCK_SIGN", "METIS_RECOVERY_NOTICE_SIGN"}

func (p SigningPurpose) String() string {
	if p == 0 || int(p) >= len(signingDomains) {
		return fmt.Sprintf("SigningPurpose(%d)", uint8(p))
	}
	return signingDomains[p]
}

func SigningDigest[T any](p SigningPurpose, value *T) (SignDigest, error) {
	if p == 0 || int(p) >= len(signingDomains) {
		return SignDigest{}, fmt.Errorf("invalid signing purpose %d", p)
	}
	r, err := HashTreeRoot(value)
	if err != nil {
		return SignDigest{}, err
	}
	return DeriveSignDigest(HeaderRoot(r), BlockSigningDomain(objectDomain(p.String()))), nil
}

func VerifySignature[T any](p SigningPurpose, value *T, sig [65]byte, key []byte) error {
	d, err := SigningDigest(p, value)
	if err != nil {
		return err
	}
	if !crypto.ValidateSignatureValues(sig[64], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64]), true) {
		return ErrInvalidSignatureValues
	}
	pub, err := crypto.SigToPub(d[:], sig[:])
	if err != nil {
		return err
	}
	if !bytes.Equal(crypto.CompressPubkey(pub), key) {
		return fmt.Errorf("wrong signer for %s", p.String())
	}
	return nil
}

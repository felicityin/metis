package protocol

import (
	"errors"

	"github.com/ethereum/go-ethereum/crypto/keccak"
)

// Hash holds a digest in its original byte order.
type Hash [32]byte

// Keccak256 hashes canonical bytes for Metis custom commitments.
func Keccak256(input []byte) Hash {
	h := keccak.NewLegacyKeccak256()
	h.Write(input)
	var digest Hash
	return Hash(h.Sum(digest[:0]))
}

var ErrHashLength = errors.New("expected exactly 32 bytes")

// HashFromBytes copies a fixed-width value at an input boundary.
func HashFromBytes(b []byte) (Hash, error) {
	if len(b) != len(Hash{}) {
		return Hash{}, ErrHashLength
	}
	return Hash(b), nil
}

// NetworkInstanceID is supplied independently before Genesis roots are built.
type NetworkInstanceID Hash

type ProtocolProfileID Hash
type ExecutionProfileID Hash

// Profile identifies the native and execution rules applicable to a history point.
// The caller supplies both references from its authenticated context.
type Profile struct {
	Protocol  ProtocolProfileID
	Execution ExecutionProfileID
}

func hashRootWithDomain(root Hash, domain Hash) Hash {
	var preimage [len(root) + len(domain)]byte
	copy(preimage[:], root[:])
	copy(preimage[len(root):], domain[:])
	return Keccak256(preimage[:])
}

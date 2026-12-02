package protocol

import (
	"github.com/ethereum/go-ethereum/common"
	dynssz "github.com/pk910/dynamic-ssz"
)

var sszCodec = dynssz.NewDynSsz(nil)

func UnmarshalSSZ[T any](value *T, input []byte) error {
	return sszCodec.UnmarshalSSZ(value, input)
}
func SizeSSZ[T any](value *T) (int, error)              { return sszCodec.SizeSSZ(value) }
func MarshalSSZ[T any](value *T) ([]byte, error)        { return sszCodec.MarshalSSZ(value) }
func HashTreeRoot[T any](value *T) (common.Hash, error) { return sszCodec.HashTreeRoot(value) }

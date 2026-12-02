package execution

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/stateless"
	"github.com/ethereum/go-ethereum/core/types"
)

// witnessHeaders keeps geth's BLOCKHASH collector safe across the execution
// Genesis boundary. Placeholder headers never leave this collection.
type witnessHeaders struct {
	chain   stateless.HeaderReader
	genesis uint64
	err     error
}

func (r *witnessHeaders) GetHeader(hash common.Hash, number uint64) *types.Header {
	if number >= r.genesis {
		if h := r.chain.GetHeader(hash, number); h != nil {
			return h
		}
		if r.err == nil {
			r.err = blockHashUnavailable(number)
		}
	}
	// Geth's collector walks header pointers even after a failed lookup.
	return &types.Header{Number: new(big.Int).SetUint64(number)}
}

func (r *witnessHeaders) finish(w *stateless.Witness) error {
	if r.err != nil {
		return r.err
	}
	for len(w.Headers) > 0 && w.Headers[len(w.Headers)-1].Number.Uint64() < r.genesis {
		w.Headers = w.Headers[:len(w.Headers)-1]
	}
	return nil
}

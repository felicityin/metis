package chainview

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/filtermaps"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
)

// NewLogMatcher opens a query on the node's optional derived log index.
func (n *View) NewLogMatcher() filtermaps.MatcherBackend {
	if n.logIndex != nil {
		return n.logIndex.NewMatcherBackend()
	}
	return nil
}

func (n *View) LogIndexView() *filtermaps.ChainView {
	return filtermaps.NewChainView(logIndexChain{n}, n.Head().E, n.Head().ExecutionHash)
}

func (n *View) LogIndexCutoff() uint64 {
	// chainsnapshot.Snapshot installation saves the base header and body without receipts.
	// FilterMaps starts at the block after a nonzero cutoff.
	if base, ok := n.backend.SnapshotHead(); ok {
		return base.E
	}
	return n.image.Execution.Number
}

type logIndexChain struct{ *View }

func (n logIndexChain) GetCanonicalHash(height uint64) common.Hash {
	if height < n.image.Execution.Number || height > n.Head().E {
		return common.Hash{}
	}
	return rawdb.ReadCanonicalHash(n.el, height)
}

func (n logIndexChain) GetRawReceipts(hash common.Hash, height uint64) types.Receipts {
	header := n.GetHeader(hash, height)
	if header == nil {
		return nil
	}
	if base, ok := n.backend.SnapshotHead(); ok && hash == base.ExecutionHash {
		// Geth needs a receipt list to render the cutoff delimiter.
		// The cutoff block itself is outside the indexed range.
		return types.Receipts{}
	}
	receipts, _, _ := n.ExecutionChain().RawBlockReceipts(header)
	return receipts
}

func (n logIndexChain) GetReceiptsByHash(hash common.Hash) types.Receipts {
	header := n.GetHeaderByHash(hash)
	if header == nil {
		return nil
	}
	receipts, _, err := n.ExecutionChain().BlockReceipts(header)
	if err != nil {
		return nil
	}
	return receipts
}

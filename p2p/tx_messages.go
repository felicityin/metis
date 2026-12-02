package p2p

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/metisl2/metis/protocol"
)

type TxInventoryRequest struct {
	After common.Hash
	Limit uint64
}

type TxAnnouncement struct {
	Hash common.Hash
	Size uint32
}

type TxInventoryPage struct {
	Items []TxAnnouncement `ssz-max:"64"`
}

type TxPullRequest struct {
	Hashes []common.Hash `ssz-max:"64"`
	Budget uint32
}

type TxResponse struct {
	Items [][]byte `ssz-max:"64,131072"`
}

func (r TxResponse) Decode(q TxPullRequest) ([]*types.Transaction, error) {
	remaining := map[common.Hash]bool{}
	for _, h := range q.Hashes {
		remaining[h] = true
	}
	txs := make([]*types.Transaction, 0, len(r.Items))
	for _, data := range r.Items {
		if len(data) > int(q.Budget) {
			return nil, errors.New("transaction response exceeds budget")
		}
		q.Budget -= uint32(len(data)) // #nosec G115 -- checked against remaining uint32 budget
		tx := new(types.Transaction)
		if err := tx.UnmarshalBinary(data); err != nil {
			return nil, err
		}
		h := tx.Hash()
		if !remaining[h] {
			return nil, errors.New("unrequested or duplicate transaction")
		}
		delete(remaining, h)
		txs = append(txs, tx)
	}
	return txs, nil
}

func (q TxPullRequest) EncodeResponse(lookup func(common.Hash) *types.Transaction) ([]byte, error) {
	if len(q.Hashes) == 0 || q.Budget == 0 || q.Budget > TxLimit {
		return nil, errors.New("invalid transaction request")
	}
	var resp TxResponse
	seen := map[common.Hash]bool{}
	for _, h := range q.Hashes {
		if seen[h] {
			return nil, errors.New("duplicate transaction request")
		}
		seen[h] = true
		tx := lookup(h)
		if tx != nil && tx.Size() <= uint64(q.Budget) {
			data, err := tx.MarshalBinary()
			if err != nil {
				return nil, err
			}
			resp.Items = append(resp.Items, data)
			q.Budget -= uint32(len(data)) // #nosec G115 -- checked against remaining uint32 budget
		}
	}
	return protocol.MarshalSSZ(&resp)
}

// Select a prefix that fits one Pull. A locally inadmissible large transaction
// must not keep other entries on the same inventory page from being fetched.
func PlanTxPull(items []TxAnnouncement, lookup func(common.Hash) *types.Transaction) (TxPullRequest, int, error) {
	seen := map[common.Hash]bool{}
	q := TxPullRequest{Budget: TxLimit}
	remaining := q.Budget
	covered := 0
	for i, item := range items {
		if seen[item.Hash] || item.Size == 0 || item.Size > TxLimit {
			return q, 0, errors.New("invalid transaction announcement")
		}
		seen[item.Hash] = true
		if i != covered {
			continue
		}
		if lookup(item.Hash) == nil {
			if item.Size > remaining {
				continue
			}
			remaining -= item.Size
			q.Hashes = append(q.Hashes, item.Hash)
		}
		covered++
	}
	return q, covered, nil
}

func (h *Host) FetchTransactions(ctx context.Context, id peer.ID, q TxPullRequest) ([]*types.Transaction, error) {
	request, err := protocol.MarshalSSZ(&q)
	if err != nil {
		return nil, err
	}
	raw, err := h.Call(ctx, id, TransactionsByHash, request)
	if err != nil {
		return nil, err
	}
	var resp TxResponse
	if err = Decode(raw, &resp); err != nil {
		return nil, err
	}
	return resp.Decode(q)
}

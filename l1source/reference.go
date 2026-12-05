package l1source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"time"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/metisl2/metis/internal/jsonfile"
)

// ErrReferencePending means the independent full node has not confirmed the selected fact.
var ErrReferencePending = errors.New("independent source has not confirmed the anchor")

// Reference checks an authenticated finalized anchor against an independently operated
// full Beacon/Execution pair, including the actual local canonical execution header.
type Reference struct{ BeaconURL, ExecutionURL string }

const referenceRequestTimeout = 20 * time.Second

// Each RPC is bounded independently. Catch-up may require many successful calls.
func referenceCall[T any](ctx context.Context, call func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, referenceRequestTimeout)
	defer cancel()
	return call(ctx)
}

func (r Reference) execution(ctx context.Context) (*ethclient.Client, error) {
	return referenceCall(ctx, func(ctx context.Context) (*ethclient.Client, error) {
		return ethclient.DialContext(ctx, r.ExecutionURL)
	})
}

func referenceHeader(ctx context.Context, el *ethclient.Client, hash common.Hash) (*types.Header, error) {
	return referenceCall(ctx, func(ctx context.Context) (*types.Header, error) {
		return el.HeaderByHash(ctx, hash)
	})
}

func referenceHeaderAt(ctx context.Context, el *ethclient.Client, number uint64) (*types.Header, error) {
	return referenceCall(ctx, func(ctx context.Context) (*types.Header, error) {
		return el.HeaderByNumber(ctx, new(big.Int).SetUint64(number))
	})
}

// ReadReferences loads the two independently operated full-node pairs.
func ReadReferences(path string) (Reference, Reference, error) {
	pairs, err := jsonfile.Read[struct{ BN0, EL0, BN1, EL1 string }](path)
	if err != nil {
		return Reference{}, Reference{}, err
	}
	if pairs.BN0 == "" || pairs.BN1 == "" || pairs.EL0 == "" || pairs.EL1 == "" ||
		pairs.BN0 == pairs.BN1 || pairs.EL0 == pairs.EL1 {
		return Reference{}, Reference{}, errors.New("two independent CL/EL pairs required")
	}
	return Reference{pairs.BN0, pairs.EL0}, Reference{pairs.BN1, pairs.EL1}, nil
}

func (r Reference) Confirm(ctx context.Context, a Anchor) error {
	beaconCtx, cancel := context.WithTimeout(ctx, referenceRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(beaconCtx, http.MethodGet, r.BeaconURL+"/eth/v1/beacon/headers/"+strconv.FormatUint(a.BeaconSlot, 10), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req) // #nosec G704 -- operator-configured full Beacon node.
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: missing Beacon header", ErrReferencePending)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("reference Beacon header: %w", rpc.HTTPError{StatusCode: resp.StatusCode, Status: resp.Status})
	}
	var view struct {
		Finalized  bool
		Optimistic *bool `json:"execution_optimistic"`
		Data       struct {
			Canonical bool
			Root      common.Hash
		}
	}
	if err = json.NewDecoder(resp.Body).Decode(&view); err != nil {
		return err
	}
	if view.Optimistic == nil {
		return errors.New("reference missing execution optimism status")
	}
	if !view.Finalized || *view.Optimistic {
		return fmt.Errorf("%w: Beacon header not finalized and fully executed", ErrReferencePending)
	}
	if !view.Data.Canonical || view.Data.Root != a.Finality {
		return errors.New("reference canonical finalized Beacon header differs")
	}
	el, err := r.execution(ctx)
	if err != nil {
		return err
	}
	defer el.Close()
	header, err := referenceHeaderAt(ctx, el, a.Number)
	if errors.Is(err, ethereum.NotFound) {
		return fmt.Errorf("%w: missing execution header", ErrReferencePending)
	}
	if err != nil {
		return err
	}
	if header.Hash() != a.Execution {
		return errors.New("reference canonical execution hash differs")
	}
	return nil
}

// ArchivedFacts confirms finalized execution facts from previously authenticated captures.
type ArchivedFacts map[common.Hash]Anchor

func (a ArchivedFacts) Confirm(_ context.Context, check Anchor) error {
	v, ok := a[check.Finality]
	if !ok || v.Execution != check.Execution || v.State != check.State || v.Number != check.Number || v.Time != check.Time || v.BeaconSlot != check.BeaconSlot || v.ForkVersion != check.ForkVersion || v.BaseFee.Cmp(check.BaseFee) != 0 || v.BlobFee.Cmp(check.BlobFee) != 0 {
		return fmt.Errorf("unknown archived finalized fact at %d", check.Number)
	}
	return nil
}

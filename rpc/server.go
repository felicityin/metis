package rpc

import (
	"context"
	"runtime/debug"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/filtermaps"
	elstate "github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/stateless"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/metisl2/metis/chainview"
	"github.com/metisl2/metis/execution"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/state"
)

type Pool interface {
	Submit([]byte) (common.Hash, error)
	PooledTransactionAt(common.Hash, protocol.Head) (*types.Transaction, bool)
	PendingAccount(common.Address) (nextNonce uint64, ready, queued types.Transactions, err error)
	CanEstimateFees() bool
	Estimate(context.Context, common.Address, []byte, uint64) (protocol.Open, *execution.FeeEstimate, error)
}

// InstalledView provides the installed history selected for one RPC request.
type InstalledView interface {
	SettlementView() (protocol.SettlementView, error)
	ExecutionChain() execution.Chain
	NewLogMatcher() filtermaps.MatcherBackend
	Head() protocol.Head
	ExecutionWitness(context.Context, *types.Header) (*stateless.ExtWitness, error)
	TransactionPrefixWitness(context.Context, *types.Header, uint64) (*execution.TransactionInterval, error)
	SystemCalls(context.Context, uint64) (*execution.SystemCalls, error)
	TraceTransaction(context.Context, common.Hash, *tracing.Hooks) error
	ReplayTransactions(context.Context, *types.Header, *uint64, execution.TransactionTrace) (*elstate.StateDB, error)
	InstalledHeadAt(uint64) (protocol.Head, error)
	SignedHeaderAt(uint64) (protocol.SignedHeader, error)
	ExecutionRequests(common.Hash) ([][]byte, error)
	InstalledRecord(uint64) ([]byte, error)
	VaultFlows(*types.Header) (*execution.VaultFlows, error)
	DAFeeConfig(uint64) (*protocol.DAFeeConfig, error)
	PublishedAnchorAt(uint64, common.Hash) (*protocol.SourcePublication, error)
	LedgerStateAt(context.Context, uint64) (protocol.Head, state.BidState, error)
	NativeStateAt(uint64) (protocol.Head, state.BidState, error)
	ReplayInput(context.Context, uint64) (*chainview.ReplayInput, error)
	ReplayWitnessPart(ctx context.Context, height, offset, size uint64) ([]byte, error)
}
type Clock interface{ Now() uint64 }

type ethAPI struct {
	read       func() InstalledView
	pool       Pool
	oracle     *execution.GasPriceOracle
	traceSlots traceSlots
}
type metisAPI struct {
	eth   *ethAPI
	clock Clock
}

// NewServer binds requests to installed views supplied by the node.
func NewServer[V InstalledView](view func() V, pool Pool, clock Clock, opts ...Option) (*rpc.Server, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	s := rpc.NewServer()
	s.SetBatchLimits(node.DefaultConfig.BatchRequestLimit, node.DefaultConfig.BatchResponseMaxSize)
	read := func() InstalledView { return view() }
	eth := &ethAPI{read: read, pool: pool, oracle: execution.NewGasPriceOracle(read().ExecutionChain().Config()), traceSlots: make(traceSlots, maxConcurrentTraces)}
	if err := s.RegisterName("eth", eth); err != nil {
		return nil, err
	}
	if err := s.RegisterName("net", (*netAPI)(eth)); err != nil {
		return nil, err
	}
	version := "dev"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	if err := s.RegisterName("web3", web3API{version: "Metis/" + version}); err != nil {
		return nil, err
	}
	if err := s.RegisterName("txpool", &poolAPI{eth}); err != nil {
		return nil, err
	}
	native := nativeAPI{read: read, replayConfig: o.replayConfig}
	if err := s.RegisterName("debug", &debugAPI{read: read, slots: eth.traceSlots}); err != nil {
		return nil, err
	}
	if err := s.RegisterName("metis", &native); err != nil {
		return nil, err
	}
	if !pool.CanEstimateFees() {
		return s, nil
	}
	if err := s.RegisterName("metis", &metisAPI{eth, clock}); err != nil {
		return nil, err
	}
	return s, nil
}

type netAPI ethAPI

func (a *netAPI) Version() string { return (*ethAPI)(a).ChainId().ToInt().String() }

type web3API struct{ version string }

func (a web3API) ClientVersion() string { return a.version }

func (a *ethAPI) SendRawTransaction(raw hexutil.Bytes) (common.Hash, error) {
	return a.pool.Submit(raw)
}
func (a *ethAPI) GetTransactionReceipt(hash common.Hash) (*FeeReceipt, error) {
	return ReadReceipt(a.read().ExecutionChain(), hash)
}
func (a *metisAPI) EstimateTransactionFees(ctx context.Context, from common.Address, raw hexutil.Bytes) (*FeeEstimate, error) {
	open, e, err := a.eth.pool.Estimate(ctx, from, raw, a.clock.Now())
	if err != nil {
		return nil, err
	}
	return &FeeEstimate{
		Parent: open.Parent.BlockID, Height: hexutil.Uint64(open.Height), HeightContext: open.HeightContext, Profile: open.ProtocolProfile,
		Gas: hexutil.Uint64(e.Gas), ExecutionBudget: (*hexutil.Big)(e.ExecutionBudget),
		DAGasUsed: hexutil.Uint64(e.DAGasUsed), DAGasPrice: hexutil.Uint64(e.DAGasPrice), DAFee: (*hexutil.Big)(e.DAFee),
		Total: (*hexutil.Big)(e.Total), Required: (*hexutil.Big)(e.Required),
	}, nil
}

type FeeEstimate struct {
	Parent          common.Hash    `json:"parentBlockId"`
	Height          hexutil.Uint64 `json:"height"`
	HeightContext   common.Hash    `json:"heightContextRef"`
	Profile         common.Hash    `json:"protocolProfileId"`
	Gas             hexutil.Uint64 `json:"gas"`
	ExecutionBudget *hexutil.Big   `json:"executionFeeBudget"`
	DAGasUsed       hexutil.Uint64 `json:"daGasUsed"`
	DAGasPrice      hexutil.Uint64 `json:"daGasPrice"`
	DAFee           *hexutil.Big   `json:"daFee"`
	Total           *hexutil.Big   `json:"estimatedTotalNetworkFee"`
	Required        *hexutil.Big   `json:"requiredBalance"`
}

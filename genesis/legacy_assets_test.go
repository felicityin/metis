package genesis

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	evmstate "github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm/runtime"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/metisl2/metis/internal/jsonfile"
)

func TestFrozenMappingApprovalDescriptor(t *testing.T) {
	vector, err := jsonfile.Read[struct {
		Approval                 LegacyAssetApproval
		Root, ControllerCodeHash common.Hash
	}]("../spec/testvectors/migration/asset-approval.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*LegacyAssetApproval)
		want   string
	}{
		{"wrong asset ID", func(a *LegacyAssetApproval) { a.Mapping.AssetId = common.Hash{} }, "mapping version"},
		{"zero version", func(a *LegacyAssetApproval) { a.Mapping.Version = 0 }, "mapping version"},
		{"absent adapter", func(a *LegacyAssetApproval) { a.Mapping.L1Adapter = common.Address{} }, "adapter or escrow"},
		{"missing underlying code", func(a *LegacyAssetApproval) { a.Mapping.L1TokenCode = common.Hash{} }, "ERC20 underlying"},
		{"ERC20 against native ETH", func(a *LegacyAssetApproval) {
			a.Mapping.AssetType = 2
			a.Mapping.L1Token = common.Address{}
			a.Mapping.AssetId = common.HexToHash("0x6256061c6068b4bff449bfb7458d5b37f4e674f8cf2fe17f43a6c90724cd8adc")
		}, "native ETH mapping"},
		{"ERC20 against native METIS", func(a *LegacyAssetApproval) {
			a.Mapping.AssetType = 3
			a.Mapping.AssetId = common.HexToHash("0x170f8c84245398bbae60d8ed6987d83d470dcabf4db133f4b38c9c4797ad0a6f")
		}, "native METIS mapping"},
		{"empty representation code", func(a *LegacyAssetApproval) { a.Mapping.L2TokenCode = types.EmptyCodeHash }, "representation code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := vector.Approval
			tc.change(&a)
			m := Manifest{Instance: a.Mapping.L2Network, GenericBridge: &GenericBridge{}, Migration: &FinalMigrationManifest{
				PreservedTokens: []common.Address{a.Mapping.L2Token}, ApprovedMappings: vector.Root, AssetApprovals: []LegacyAssetApproval{a},
			}}
			inventory := map[common.Hash]migrationAccount{crypto.Keccak256Hash(a.Mapping.L2Token[:]): {CodeHash: a.Mapping.L2TokenCode}}
			err := m.verifyMappingApprovals("../contracts/out", a.Mapping.L1Network, vector.ControllerCodeHash, inventory)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestFrozenMappingApprovalOpeningLiabilities(t *testing.T) {
	artifact, err := jsonfile.Read[struct {
		Bytecode struct{ Object hexutil.Bytes }
	}]("../contracts/out/LegacyAsset.t.sol/HistoricalRepresentation.json")
	if err != nil {
		t.Fatal(err)
	}
	db, err := evmstate.New(types.EmptyRootHash, evmstate.NewDatabaseForTesting())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &runtime.Config{State: db, Origin: common.HexToAddress("0xfeed")}
	underlying := common.HexToAddress("0xabcd")
	create := func(l1Token common.Address) common.Address {
		t.Helper()
		_, addr, _, err := runtime.Create(append(artifact.Bytecode.Object, common.LeftPadBytes(l1Token[:], 32)...), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return addr
	}
	enabled, pending := create(underlying), create(underlying)
	otherAsset := create(common.HexToAddress("0xbdef"))
	// The installed native supply is 3 Gwei. The reserve holds 1 Gwei minus 9 Wei.
	db.SetBalance(development.SystemAddresses.L2NativeReserve, uint256.NewInt(999_999_991), tracing.BalanceChangeUnspecified)
	m := Manifest{SupplyGwei: 3, Migration: &FinalMigrationManifest{
		PreservedTokens: []common.Address{enabled, pending, otherAsset}, L2ETHSupplyWei: uint256.NewInt(25),
	}}
	var first LegacyAssetApproval
	first.Mapping.AssetType = standardERC20Asset
	first.Mapping.Version = 1
	first.Mapping.L2Token, first.Mapping.L1Token, first.Mapping.Decimals = enabled, underlying, 6
	first.Acceptance.TotalLiability = big.NewInt(200)
	first.Acceptance.AttributableBacking = big.NewInt(200)
	second := first
	second.Mapping.Version = 2

	for _, tc := range []struct {
		name      string
		assetType uint8
		liability int64
		decimals  uint8
		want      string
	}{
		{"shared backing covers both tokens once", standardERC20Asset, 200, 6, ""},
		{"both versions omit pending token", standardERC20Asset, 100, 6, "below Genesis supply"},
		{"reject incorrect precision", standardERC20Asset, 200, 18, "decimals differ"},
		{"exact ETH opening", nativeETHAsset, 25, 18, ""},
		{"incomplete ETH supply", nativeETHAsset, 24, 18, "below Genesis supply"},
		{"exact native METIS opening", nativeMETISAsset, 2_000_000_009, 18, ""},
		{"one native Wei missing", nativeMETISAsset, 2_000_000_008, 18, "below Genesis supply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approvals := []LegacyAssetApproval{first, second}
			for n := range approvals {
				a := &approvals[n]
				a.Mapping.AssetType, a.Mapping.Decimals = tc.assetType, tc.decimals
				a.Acceptance.TotalLiability = big.NewInt(tc.liability)
				a.Acceptance.AttributableBacking = big.NewInt(tc.liability)
			}
			m.Migration.AssetApprovals = approvals
			err := m.checkOpeningLiabilities(runtime.NewEnv(cfg))
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

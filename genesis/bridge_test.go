package genesis

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source"
)

func TestGenericBridgeGenesis(t *testing.T) {
	authority, err := jsonfile.Read[l1source.Authority](authorityPath)
	if err != nil {
		t.Fatal(err)
	}
	// The routes are deployment identities supplied by the genesis ceremony.
	// Initial installation does not require either remote business to be enabled.
	route := BridgeProxy{
		Proxy:          BridgeDeployment{common.HexToAddress("0x1234"), common.HexToHash("0x1111")},
		Implementation: BridgeDeployment{common.HexToAddress("0x5678"), common.HexToHash("0x2222")},
	}
	path := writeManifest(t, func(m *Manifest) {
		m.GenericBridge = &GenericBridge{
			Owner: m.HubOwner, L1METISToken: common.HexToAddress("0x7890"), L1ChainID: authority.Chain.ChainID.Uint64(),
			Settlement: route, Hub: route, Receiver: route, SettlementInstance: common.HexToHash("0x44"), SettlementProfile: common.HexToHash("0x55"),
			L1OutboxInstance: common.HexToHash("0x66"), L2OutboxInstance: common.HexToHash("0x77"),
			EpochCapacity: 300, MaxTargetGas: 100000, MaxDataBytes: 4096, FixedFeeWei: big.NewInt(13),
		}
	})
	i := image(t, path)
	helper, err := jsonfile.Read[struct {
		Bytecode, DeployedBytecode struct{ Object hexutil.Bytes }
	}]("../contracts/out/NativeTransfer.sol/NativeTransfer.json")
	if err != nil {
		t.Fatal(err)
	}
	factory := params.DeterministicFactoryAddress
	addr := crypto.CreateAddress2(factory, crypto.Keccak256Hash([]byte("Metis.NativeTransfer.v1")), crypto.Keccak256(helper.Bytecode.Object))
	acc := i.Execution.Alloc[addr]
	if acc.Nonce != 1 || !bytes.Equal(acc.Code, helper.DeployedBytecode.Object) || i.Execution.Alloc[factory].Nonce != 2 {
		t.Fatal("factory and immutable forwarder do not reflect the Genesis CREATE2")
	}
	dir := t.TempDir()
	if err = i.Install(dir); err != nil {
		t.Fatal(err)
	}
	if err = i.Verify(dir); err != nil {
		t.Fatal(err)
	}
	if i.FrozenExecution().OutboxDomain == (common.Hash{}) {
		t.Fatal("missing EndBlock domain")
	}
}

package genesis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethdb/pebble"
	"github.com/ethereum/go-ethereum/params"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/state"
)

const (
	manifestPath  = "../spec/genesis/manifest.json"
	authorityPath = "../spec/genesis/authority.json"
	evidencePath  = "../spec/genesis/evidence.json"
)

func image(t *testing.T, m string) *Image {
	t.Helper()
	i, err := Build(m, authorityPath, evidencePath, "../contracts/out")
	if err != nil {
		t.Fatal(err)
	}
	return i
}
func writeManifest(t *testing.T, edit func(*Manifest)) string {
	t.Helper()
	m, err := jsonfile.Read[Manifest](manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	edit(&m)
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "manifest.json")
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}
func TestFreshGenesis(t *testing.T) {
	expected, err := jsonfile.Read[Commitments]("../spec/genesis/commitments.json")
	if err != nil {
		t.Fatal(err)
	}
	vector, err := jsonfile.Read[[]Record]("../spec/testvectors/genesis_state.json")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		i := image(t, manifestPath)
		got, _ := json.Marshal(i.Records)
		want, _ := json.Marshal(vector)
		if i.Commitments != expected || !bytes.Equal(got, want) {
			t.Fatal("published genesis commitments or records differ")
		}
		dir := t.TempDir()
		if err = i.Install(dir); err != nil {
			t.Fatal(err)
		}
		if err = i.Verify(dir); err != nil {
			t.Fatal(err)
		}
		if err = i.Install(dir); err == nil || err.Error() != "both genesis databases already exist; use verify" {
			t.Fatalf("reinstall existing Genesis: %v", err)
		}
		if err = i.Verify(dir); err != nil {
			t.Fatal(err)
		}
	}
}

// Preserve total supply so only bid eligibility can invalidate these manifests.
func setAllBonds(m *Manifest, bond uint64) {
	for i, member := range m.Sequencers {
		m.LiquidGwei += member.BondGwei
		m.LiquidGwei -= bond
		m.Sequencers[i].BondGwei = bond
	}
}
func TestGenesisSecondMemberEligible(t *testing.T) {
	path := writeManifest(t, func(m *Manifest) {
		m.LiquidGwei += m.Sequencers[0].BondGwei - (m.MinBondGwei - 1)
		m.Sequencers[0].BondGwei = m.MinBondGwei - 1
	})
	i := image(t, path)
	if err := i.Install(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	s, err := i.BidState()
	if err != nil {
		t.Fatal(err)
	}
	if s.Members[1].EverQualified || !s.Members[2].EverQualified {
		t.Fatal("wrong initial member qualification")
	}
	if err := s.ValidateBid(1, 1); err == nil || err.Error() != "bid outside parent budget" {
		t.Fatalf("underfunded first member: %v", err)
	}
	if err := s.ValidateBid(2, 1); err != nil {
		t.Fatalf("eligible second member: %v", err)
	}
}

func TestRewardPoolBoundaries(t *testing.T) {
	for _, pool := range []uint64{0, 4, 5} {
		path := writeManifest(t, func(m *Manifest) {
			m.LiquidGwei += m.RewardPoolGwei - pool
			m.RewardPoolGwei = pool
			m.Economics.FixedRewardGwei = 5
		})
		i := image(t, path)
		s, err := i.BidState()
		if err != nil {
			t.Fatal(err)
		}
		next, err := s.ApplyBid(1, 1)
		if err != nil {
			t.Fatal(err)
		}
		key := state.RewardKey{Kind: state.SequencerRewardClaimable, Index: 1, Beneficiary: s.Members[1].Beneficiary}
		claim, ok, err := next.Tree.Get(key)
		if err != nil {
			t.Fatal(err)
		}
		if pool == 5 {
			if !ok || claim.Total.Uint64() != 5 || next.Custody.RewardPoolGwei != 0 {
				t.Fatal("exactly funded reward")
			}
		} else if ok || next.Custody.RewardPoolGwei != pool {
			t.Fatal("partial or deferred reward")
		}
		other := s.Members[2]
		_, credited, err := next.Tree.Get(state.RewardKey{Kind: state.SequencerRewardClaimable, Index: 2, Beneficiary: other.Beneficiary})
		if err != nil || credited || next.Members[2] != other {
			t.Fatal("reward or bid charged to the other sequencer", err)
		}
		if s.Custody.RewardPoolGwei != pool || s.Members[1].ActiveGwei != 21000 {
			t.Fatal("mutated parent")
		}
	}
}
func TestGenesisWithoutAuthorizedExecutor(t *testing.T) {
	image(t, writeManifest(t, func(m *Manifest) { m.Operator = common.Address{} }))
}

func TestRejectGenesisInputs(t *testing.T) {
	badKey := make([]byte, 33)
	_, keyErr := crypto.DecompressPubkey(badKey)
	if keyErr == nil {
		t.Fatal("test key must be invalid")
	}
	for _, tc := range []struct {
		name, want string
		edit       func(*Manifest)
	}{
		{"bond below minimum", "no positive eligible bid", func(m *Manifest) { setAllBonds(m, m.MinBondGwei-1) }},
		{"no excess", "no positive eligible bid", func(m *Manifest) { setAllBonds(m, m.MinBondGwei) }},
		{"jail duration outside profile", "genesis duration outside profile range", func(m *Manifest) { m.Economics.JailSeconds = state.MaxDurationSeconds + 1 }},
		{"principal delay outside profile", "genesis duration outside profile range", func(m *Manifest) { m.Economics.WithdrawalDelaySeconds = state.MaxDurationSeconds + 1 }},
		{"no positive bid", "no positive eligible bid", func(m *Manifest) { m.MaxBidGwei = 0 }},
		{"invalid validator", keyErr.Error(), func(m *Manifest) { m.Validator.Key = badKey }},
		{"invalid second sequencer key", keyErr.Error(), func(m *Manifest) { m.Sequencers[1].Key = badKey }},
		{"duplicate sequencer key", "invalid sequencer identity", func(m *Manifest) { m.Sequencers[1].Key = m.Sequencers[0].Key }},
		{"missing executor owner", "missing genesis role", func(m *Manifest) { m.ExecutorOwner = common.Address{} }},
		{"double counted bond", "native supply mismatch", func(m *Manifest) { m.SupplyGwei += m.Sequencers[0].BondGwei }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(writeManifest(t, tc.edit), authorityPath, evidencePath, "../contracts/out")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}
func TestRejectDatabaseMismatch(t *testing.T) {
	i := image(t, manifestPath)
	dir := t.TempDir()
	if err := i.Install(dir); err != nil {
		t.Fatal(err)
	}
	foreign := image(t, writeManifest(t, func(m *Manifest) { m.DAOwner = m.Operator }))
	other := t.TempDir()
	if err := foreign.Install(other); err != nil {
		t.Fatal(err)
	}
	el := filepath.Join(dir, "genesis", "el")
	if err := os.Rename(el, filepath.Join(dir, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := i.Verify(dir); err == nil || !strings.HasPrefix(err.Error(), "open EL:") {
		t.Fatalf("missing EL: %v", err)
	}
	if err := i.Install(dir); err == nil || !strings.Contains(err.Error(), "missing or inaccessible el database") {
		t.Fatalf("partial installation: %v", err)
	}
	if err := os.Rename(filepath.Join(other, "genesis", "el"), el); err != nil {
		t.Fatal(err)
	}
	if err := i.Verify(dir); err == nil || err.Error() != "EL genesis header mismatch" {
		t.Fatalf("mixed genesis installations: %v", err)
	}
	if err := os.Rename(el, filepath.Join(other, "genesis", "el")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "saved"), el); err != nil {
		t.Fatal(err)
	}
	if err := i.Verify(dir); err != nil {
		t.Fatal("restored database pair", err)
	}
	db, err := pebble.New(filepath.Join(dir, "genesis", "cl"), 16, 16, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Delete(i.Records[0].Path[:]); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = i.Verify(dir); err == nil || err.Error() != fmt.Sprintf("CL namespace %d differs", i.Records[0].Namespace) {
		t.Fatal("missing CL preimage", err)
	}
}
func TestMissingExecutionCode(t *testing.T) {
	i := image(t, manifestPath)
	dir := t.TempDir()
	if err := i.Install(dir); err != nil {
		t.Fatal(err)
	}
	db, err := pebble.New(filepath.Join(dir, "genesis", "el"), 16, 16, "", false)
	if err != nil {
		t.Fatal(err)
	}
	rawdb.DeleteCode(db, crypto.Keccak256Hash(i.Execution.Alloc[development.SystemAddresses.L1Origin].Code))
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = i.Verify(dir); err == nil || err.Error() != fmt.Sprintf("EL account %s differs", development.SystemAddresses.L1Origin) {
		t.Fatalf("missing L1Origin runtime: %v", err)
	}
}

// Recompute the block commitments after each alteration. A root equality check
// alone would accept these images; the installed-state checks must reject them.
func TestRejectInvalidCommittedPredeploy(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		alter      func(*Image)
	}{
		{"wrong DA owner", fmt.Sprintf("predeploy %s owner() differs", development.SystemAddresses.L2DARegistry), func(i *Image) {
			acc := i.Execution.Alloc[development.SystemAddresses.L2DARegistry]
			acc.Storage[common.Hash{}] = common.BytesToHash(i.manifest.Operator[:])
		}},
		{"wrong L1Origin", fmt.Sprintf("predeploy %s latest() differs", development.SystemAddresses.L1Origin), func(i *Image) {
			acc := i.Execution.Alloc[development.SystemAddresses.L1Origin]
			for k, v := range acc.Storage {
				if v == i.origin.StateRoot {
					acc.Storage[k] = common.HexToHash("0x01")
					return
				}
			}
		}},
		{"enabled reserve", fmt.Sprintf("predeploy %s is not disabled", development.SystemAddresses.L2NativeReserve), func(i *Image) {
			acc := i.Execution.Alloc[development.SystemAddresses.L2NativeReserve]
			acc.Code = []byte{0}
			i.Execution.Alloc[development.SystemAddresses.L2NativeReserve] = acc
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := image(t, manifestPath)
			tc.alter(i)
			b := i.Execution.ToBlock()
			if i.Commitments.ExecutionBlockHash == b.Hash() {
				t.Fatal("test failed to alter execution state")
			}
			i.Commitments.ExecutionStateRoot = b.Root()
			i.Commitments.ExecutionBlockHash = b.Hash()
			configRoot, err := protocol.HashTreeRoot(&development.ExecutionConfig)
			if err != nil {
				t.Fatal(err)
			}
			i.Commitments.GenesisBlockID, err = headerID(i.manifest, i.Commitments, configRoot)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err = i.Install(dir); err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if _, err = os.Stat(filepath.Join(dir, "genesis")); !os.IsNotExist(err) {
				t.Fatal("invalid image was published")
			}
		})
	}
}

func TestL2ETHStorageLayout(t *testing.T) {
	var artifact struct {
		StorageLayout struct {
			Storage []struct {
				Label, Slot string
				Offset      int
			}
		}
	}
	src, err := os.ReadFile("../contracts/out/L2ETH.sol/L2ETH.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(src, &artifact); err != nil {
		t.Fatal(err)
	}
	fields := []string{"_balances", "_allowances", "_totalSupply", "_name", "_symbol", "l1Token", "l2Bridge"}
	slots := artifact.StorageLayout.Storage
	if len(slots) != len(fields) {
		t.Fatalf("unexpected layout: %v", slots)
	}
	for index, slot := range slots {
		if slot.Label != fields[index] || slot.Slot != strconv.Itoa(index) || slot.Offset != 0 {
			t.Fatalf("slot %d differs: %v", index, slot)
		}
	}
}

func TestGenesisAddressConflicts(t *testing.T) {
	m, err := jsonfile.Read[Manifest](manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	saved := development.SystemAddresses
	defer func() { development.SystemAddresses = saved }()
	for _, tc := range []struct {
		name string
		edit func()
	}{
		{"missing predeploy", func() { development.SystemAddresses.L2Outbox = common.Address{} }},
		{"duplicate disabled predeploy", func() { development.SystemAddresses.L2Outbox = saved.L2BridgeDispatcher }},
		{"system caller target", func() { development.SystemAddresses.L2Outbox = saved.SystemCaller }},
		{"inherited system contract", func() { development.SystemAddresses.L2Outbox = params.BeaconRootsAddress }},
		{"active precompile", func() { development.SystemAddresses.L2Outbox = common.BytesToAddress([]byte{1}) }},
		{"wrong system caller", func() { development.SystemAddresses.SystemCaller = m.Operator }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			development.SystemAddresses = saved
			tc.edit()
			_, err := executionGenesis(m, origin{}, "")
			want := "cannot occupy"
			if tc.name == "wrong system caller" {
				want = "profile system caller differs"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected address rejection, got %v", err)
			}
		})
	}
}

func TestRejectStaleAddressBindings(t *testing.T) {
	saved := development.SystemAddresses
	defer func() { development.SystemAddresses = saved }()
	development.SystemAddresses.L2RequestHub, development.SystemAddresses.L2DepositEscrow = saved.L2DepositEscrow, saved.L2RequestHub
	_, err := Build(manifestPath, authorityPath, evidencePath, "../contracts/out")
	if err == nil || !strings.Contains(err.Error(), "address bindings") {
		t.Fatalf("expected stale address bindings error, got %v", err)
	}
}

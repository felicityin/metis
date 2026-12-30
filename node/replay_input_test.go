package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"

	"github.com/metisl2/metis/consensus"
	"github.com/metisl2/metis/execution"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/testgenesis"
	"github.com/metisl2/metis/l1source"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/state"
	"github.com/metisl2/metis/storage"
)

// A height whose stored native state does not open the published source leaf,
// as a node stored it before ReplayParent existed, still serves the opening:
// the ledger replay rebuilds the tree.
func TestReplayParentBeforeStoredOpening(t *testing.T) {
	t.Parallel()
	const last = 5
	dir := archivedSourceDirectory(t)
	image := testgenesis.ApprovedFrom(t, dir)
	n := installed(t, t.TempDir(), image)
	defer func() { _ = n.Close() }()
	if err := n.ReplayDirectory(t.Context(), dir, last, nil); err != nil {
		t.Fatal(err)
	}
	network := protocol.NetworkInstanceID(image.NetworkInstanceID())
	opens := func(head protocol.Head, f state.Frontier) bool {
		_, err := state.OpenFrontier(network, state.ConsensusStateRoot(head.ConsensusRoot), f)
		return err == nil && len(f.Leaves) == 1
	}

	// Store the historical states again as they were stored before: the
	// member table and configuration only.
	view := n.InstalledView()
	heads := map[uint64]protocol.Head{}

	for h := uint64(1); h < last; h++ {
		head, err := view.InstalledHeadAt(h)
		if err != nil {
			t.Fatal(err)
		}
		heads[h] = head
		native, err := n.History().NativeAtHead(head)
		if err != nil {
			t.Fatal(err)
		}
		if !opens(head, native.Tree.OpenTyped(genesis.SourceAnchorNamespace, nil)) {
			t.Fatalf("height %d: the stored state does not open the source leaf", h)
		}
		values, err := consensus.NativeValues(native)
		if err != nil {
			t.Fatal(err)
		}
		proof, err := native.SnapshotProof(nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := rlp.EncodeToBytes(nativeSnapshot{values, proof})
		if err != nil {
			t.Fatal(err)
		}
		if err := n.stateDB.Put(storage.NativeSnapshotKey(common.Hash(native.Tree.Root())), data); err != nil {
			t.Fatal(err)
		}
		old, err := n.History().NativeAtHead(head)
		if err != nil {
			t.Fatal(err)
		}
		if common.Hash(old.Tree.Root()) != head.ConsensusRoot {
			t.Fatalf("height %d: the rewritten state has another root", h)
		}
		if opens(head, old.Tree.OpenTyped(genesis.SourceAnchorNamespace, nil)) {
			t.Fatalf("height %d: the rewritten state still opens the source leaf", h)
		}
	}

	for h, head := range heads {
		resume, err := n.InstalledView().ReplayParent(t.Context(), h)
		if err != nil {
			t.Fatalf("height %d: %v", h, err)
		}
		var frontier state.Frontier
		if err := rlp.DecodeBytes(resume.SourceFrontier, &frontier); err != nil {
			t.Fatal(err)
		}
		if !opens(head, frontier) {
			t.Fatalf("height %d: the frontier does not open under the consensus root", h)
		}
		in, err := n.InstalledView().ReplayInput(t.Context(), h)
		if err != nil {
			t.Fatal(err)
		}
		if frontier.Leaves[0].Hash != state.TypedLeaf(frontier.Leaves[0].Path, genesis.SourceAnchorNamespace, protocol.Hash(in.Published.AnchorRoot)) {
			t.Fatalf("height %d: the frontier opens another source", h)
		}
		if len(resume.OriginNodes) == 0 {
			t.Fatalf("height %d: no L1Origin nodes", h)
		}
	}

	// A replay row the ledger fallback reads is missing history, not a
	// generic failure.
	row, err := n.cl.Get(storage.ReplayKey(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.cl.Delete(storage.ReplayKey(2)); err != nil {
		t.Fatal(err)
	}
	_, err = n.InstalledView().ReplayParent(t.Context(), last-2)
	if err := n.cl.Put(storage.ReplayKey(2), row); err != nil {
		t.Fatal(err)
	}
	var missing *execution.MissingHistory
	if !errors.As(err, &missing) || missing.Kind != "replayed ledger" {
		t.Fatalf("parent without a replayed ledger row: %v", err)
	}

	// The same holds when the ledger fallback needs the signature of a
	// height: without it the parent is missing history, and the unsigned
	// replay input stays available.
	sidecar, err := n.cl.Get(storage.SignatureSidecarKey(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.cl.Delete(storage.SignatureSidecarKey(2)); err != nil {
		t.Fatal(err)
	}
	_, err = n.InstalledView().ReplayParent(t.Context(), last-2)
	unsigned, inputErr := n.InstalledView().ReplayInput(t.Context(), 2)
	if err := n.cl.Put(storage.SignatureSidecarKey(2), sidecar); err != nil {
		t.Fatal(err)
	}
	if !errors.As(err, &missing) || missing.Kind != "signed record" || missing.Height != last-2 {
		t.Fatalf("parent without a signature sidecar: %v", err)
	}
	if inputErr != nil || unsigned == nil {
		t.Fatalf("unsigned replay input without a signature sidecar: %v", inputErr)
	}
}

// Replaying history on a node with only its Genesis installed reports the
// row it lacks as a missing row, which the snapshot export maps to missing
// history.
func TestReplayedNodeMissingGenesisRow(t *testing.T) {
	t.Parallel()
	dir := archivedSourceDirectory(t)
	image := testgenesis.ApprovedFrom(t, dir)
	n := installed(t, t.TempDir(), image)
	defer func() { _ = n.Close() }()
	_, err := n.History().replayedNode(t.Context(), 2)
	if !errors.Is(err, storage.ErrMissingRow) {
		t.Fatalf("replay without installed history: %v", err)
	}
	if !strings.HasPrefix(err.Error(), "restore height 1: ") {
		t.Fatalf("replay failed at the wrong height: %v", err)
	}
}

// A height installed from an authenticated replay record has no signed
// record: its replay input carries the unsigned record only, and its parent
// openings are served as for any other height.
func TestReplayInputWithoutSignedRecord(t *testing.T) {
	t.Parallel()
	dir := archivedSourceDirectory(t)
	image := testgenesis.ApprovedFrom(t, dir)
	n := installed(t, t.TempDir(), image)
	defer func() { _ = n.Close() }()
	src, err := jsonfile.Read[l1source.History](filepath.Join(dir, "1.history.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "1.ssz"))
	if err != nil {
		t.Fatal(err)
	}
	record, err := protocol.DecodeRecord(raw)
	if err != nil {
		t.Fatal(err)
	}
	input, err := record.ReplayInputs()
	if err != nil {
		t.Fatal(err)
	}
	if err := n.StageHistory(&src); err != nil {
		t.Fatal(err)
	}
	if err := n.ApplyAcceptedReplay(t.Context(), &input); err != nil {
		t.Fatal(err)
	}
	want, err := protocol.MarshalSSZ(&input)
	if err != nil {
		t.Fatal(err)
	}
	in, err := n.InstalledView().ReplayInput(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if in.Record != nil || !bytes.Equal(in.Replay, want) || in.Head != n.Head() {
		t.Fatal("replay input differs from the accepted replay record")
	}
	parent, err := n.InstalledView().ReplayParent(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	header, err := protocol.MarshalSSZ(&input.Header)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(parent.Header, header) || len(parent.ExecutionHeader) == 0 {
		t.Fatal("parent openings differ from the accepted replay record")
	}
}

// A height that runs no block leaves the execution head at Genesis. Export
// such a height and the NORMAL after it, with the openings of the first as a
// parent, for the Rust replay that seals a shard there and resumes from it.
// The last case starts its execution chain above height zero.
func TestParentBeforeNormalExport(t *testing.T) {
	t.Parallel()

	const origin = 41
	manifest, err := jsonfile.Read[genesis.Manifest]("../spec/genesis/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	manifest.ExecutionGenesisHeight = origin
	input, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	raised := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(raised, input, 0600); err != nil {
		t.Fatal(err)
	}

	type parentCase struct {
		Name             string
		Instance         common.Hash
		ChainID          uint64
		ExecutionGenesis uint64
		Genesis          protocol.Head
		Rows             []json.RawMessage
		Header           hexutil.Bytes
		ExecutionHeader  hexutil.Bytes
		SourceFrontier   hexutil.Bytes
		OriginNodes      []hexutil.Bytes
	}
	var cases []parentCase

	for _, c := range []struct {
		name  string
		image *genesis.Image
		first protocol.CommitResult
	}{
		{"no reveal", testgenesis.Approved(t), protocol.NoReveal},
		{"invalid payload", testgenesis.Approved(t), protocol.InvalidPayload},
		{"no reveal above height zero", testgenesis.FreshPackage(t, raised), protocol.NoReveal},
	} {
		f := newRequestNodes(t, c.image)
		frozen := c.image.FrozenExecution()
		out := parentCase{
			Name:             c.name,
			Instance:         c.image.NetworkInstanceID(),
			ChainID:          c.image.Execution.Config.ChainID.Uint64(),
			ExecutionGenesis: frozen.ExecutionGenesis,
			Genesis:          f.n.Head(),
		}

		f.outcome(c.first, 0, f.seq)
		f.outcome(protocol.Normal, 1, f.other)
		if head := f.n.Head(); head.H != 2 || head.E != out.Genesis.E+1 {
			t.Fatalf("%s: head %d at execution height %d", c.name, head.H, head.E)
		}

		view := f.n.History()
		for h := uint64(1); h <= 2; h++ {
			r, err := view.Records().InstalledReplay(h)
			if err != nil {
				t.Fatal(err)
			}
			var row bytes.Buffer
			if err := view.WriteTransition(t.Context(), &row, &r); err != nil {
				t.Fatal(err)
			}
			out.Rows = append(out.Rows, row.Bytes())
		}

		parent, err := f.n.InstalledView().ReplayParent(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		out.Header, out.ExecutionHeader, out.SourceFrontier = parent.Header, parent.ExecutionHeader, parent.SourceFrontier
		for _, node := range parent.OriginNodes {
			out.OriginNodes = append(out.OriginNodes, node)
		}
		cases = append(cases, out)
	}

	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	checkVector(t, "METIS_EXECUTION_VECTOR_EXPORT", "execution-parameters", "parent-before-normal.json.gz", data)
}

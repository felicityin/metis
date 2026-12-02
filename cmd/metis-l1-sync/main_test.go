package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/internal/testarchive"
	"github.com/metisl2/metis/l1source"
)

func TestArchivedFinality(t *testing.T) {
	source := t.TempDir()
	testarchive.Extract(t, "../../spec/testvectors/source-history.tar.gz", source, "authority.json", "evidence.json", "1.history.json", "2.history.json")
	auth, err := jsonfile.Read[l1source.Authority](filepath.Join(source, "authority.json"))
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := jsonfile.Read[l1source.Evidence](filepath.Join(source, "evidence.json"))
	if err != nil {
		t.Fatal(err)
	}
	genesis, err := l1source.Authenticate(auth, evidence)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "archive[1]")
	if err = os.Mkdir(archive, 0700); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"1.history.json", "2.history.json"} {
		if err = os.Rename(filepath.Join(source, name), historyPath(archive, i+1)); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
	}()
	tips, _, err := restore(options{archive: archive, verify: true, count: 2}, dir, auth, genesis)
	if err != nil {
		t.Fatal(err)
	}
	h, err := jsonfile.Read[l1source.History](historyPath(archive, 1))
	if err != nil {
		t.Fatal(err)
	}
	interior := l1source.Anchor{Execution: h.Execution[0].Hash(), Number: h.Execution[0].Number.Uint64(), Finality: h.Beacon[0].Hash(), BeaconSlot: h.Beacon[0].Slot}
	for _, tc := range []struct {
		name     string
		a        l1source.Anchor
		conflict bool
	}{
		{"Genesis", tips[0], false}, {"previous tip", tips[1], false}, {"interval", interior, false},
		{"different old tip", l1source.Anchor{Number: tips[1].Number, BeaconSlot: tips[1].BeaconSlot}, true},
		{"different interval execution", l1source.Anchor{Number: interior.Number, BeaconSlot: interior.BeaconSlot, Finality: interior.Finality}, true},
		{"different interval Beacon", l1source.Anchor{Number: interior.Number, BeaconSlot: interior.BeaconSlot, Execution: interior.Execution}, true},
		{"earlier slot ahead of Genesis execution", l1source.Anchor{Number: genesis.Number + 1, BeaconSlot: genesis.BeaconSlot - 1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkArchived(archive, tips, tc.a)
			if tc.conflict && !errors.Is(err, l1source.ErrFinalityConflict) || !tc.conflict && err != nil {
				t.Fatalf("archived comparison: %v", err)
			}
		})
	}
}

func TestRetainedBeaconObservation(t *testing.T) {
	data, err := exec.CommandContext(t.Context(), "gzip", "-dc", "../../spec/testvectors/gloas-inherit.json.gz").Output()
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		l1source.Evidence
		Authority              l1source.Authority
		Parent, Child, Sibling json.RawMessage
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(v.Parent, &v.Light); err != nil {
		t.Fatal(err)
	}
	source, archive := t.TempDir(), t.TempDir()
	write := func(name string, input json.RawMessage) {
		if err := os.WriteFile(filepath.Join(source, name), input, 0600); err != nil {
			t.Fatal(err)
		}
	}
	authority, err := json.Marshal(v.Authority)
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(v.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	write("authority.json", authority)
	write("evidence.json", input)

	// Stop the first collector on its next poll, after the observation is durable.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var polls atomic.Int32
	beacon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		switch {
		case strings.Contains(r.URL.Path, "/bootstrap/"):
			err = json.NewEncoder(w).Encode(v.Bootstrap)
		case strings.HasSuffix(r.URL.Path, "/finality_update"):
			switch polls.Add(1) {
			case 1:
				_, err = w.Write(v.Child)
			case 2:
				cancel()
			default:
				_, err = w.Write(v.Sibling)
			}
		default:
			t.Errorf("unexpected Beacon request %s", r.URL.Path)
		}
		if err != nil {
			t.Error(err)
		}
	}))
	defer beacon.Close()
	el := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		header := v.Header
		switch req.Method {
		case "eth_getBlockByHash":
		case "eth_getBlockByNumber":
			header = v.ExecutionGenesis
		default:
			t.Errorf("unexpected EL request %s", req.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(struct {
			Version string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  *types.Header   `json:"result"`
		}{"2.0", req.ID, header}); err != nil {
			t.Error(err)
		}
	}))
	defer el.Close()
	references, err := json.Marshal(map[string]string{"bn0": beacon.URL, "el0": el.URL, "bn1": beacon.URL + "/reference", "el1": el.URL + "/reference"})
	if err != nil {
		t.Fatal(err)
	}
	write("references.json", references)
	o := options{source: source, archive: archive, references: filepath.Join(source, "references.json"), count: 1, interval: time.Millisecond}
	if err := run(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("first collector: %v", err)
	}
	if err := run(t.Context(), o); !errors.Is(err, l1source.ErrFinalityConflict) {
		t.Fatalf("conflicting sibling after restart: %v", err)
	}
	if _, err := os.Stat(historyPath(archive, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Beacon-only observation advanced the UPDATE cursor", err)
	}
	o.verify, o.count = true, 0
	if err := run(t.Context(), o); !errors.Is(err, l1source.ErrFinalityConflict) {
		t.Fatal("lost durable halt", err)
	}
}

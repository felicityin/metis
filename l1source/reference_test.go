package l1source

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/metisl2/metis/internal/jsonfile"
)

func TestReferenceAvailabilityAndDisagreement(t *testing.T) {
	e, err := jsonfile.Read[Evidence]("../spec/genesis/evidence.json")
	if err != nil {
		t.Fatal(err)
	}
	a := Anchor{Execution: e.Header.Hash(), Number: e.Header.Number.Uint64(), Finality: e.Light.Data.Finalized.Beacon.Hash()}
	for _, tc := range []struct {
		name                                     string
		status                                   int
		finalized                                bool
		root                                     common.Hash
		missingEL, differentEL, pending, success bool
	}{
		{name: "Beacon catching up", status: 404, pending: true},
		{name: "unfinalized view", status: 200, pending: true},
		{name: "canonical finalized disagreement", status: 200, finalized: true},
		{name: "EL catching up", status: 200, finalized: true, root: a.Finality, missingEL: true, pending: true},
		{name: "canonical EL disagreement", status: 200, finalized: true, root: a.Finality, differentEL: true},
		{name: "matched", status: 200, finalized: true, root: a.Finality, success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			beacon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if _, err := fmt.Fprintf(w, `{"finalized":%t,"execution_optimistic":false,"data":{"canonical":true,"root":%q}}`, tc.finalized, tc.root.Hex()); err != nil {
					t.Error(err)
				}
			}))
			defer beacon.Close()
			el := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ ID json.RawMessage }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				header := e.Header
				if tc.missingEL {
					header = nil
				}
				if tc.differentEL {
					header = e.ExecutionGenesis
				}
				w.Header().Set("Content-Type", "application/json")
				reply := struct {
					Version string          `json:"jsonrpc"`
					ID      json.RawMessage `json:"id"`
					Result  *types.Header   `json:"result"`
				}{"2.0", req.ID, header}
				if err := json.NewEncoder(w).Encode(reply); err != nil {
					t.Error(err)
				}
			}))
			defer el.Close()
			err := (Reference{BeaconURL: beacon.URL, ExecutionURL: el.URL}).Confirm(t.Context(), a)
			if (err == nil) != tc.success || errors.Is(err, ErrReferencePending) != tc.pending || errors.Is(err, ErrFinalityConflict) {
				t.Fatalf("unexpected reference outcome: %v", err)
			}
		})
	}
}

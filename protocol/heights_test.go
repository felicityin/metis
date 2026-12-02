package protocol_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/metisl2/metis/protocol"
)

func coordinates(p protocol.Heights) [3]uint64 {
	return [3]uint64{uint64(p.H), uint64(p.SlotNumber()), uint64(p.E)}
}

func TestHeightVectors(t *testing.T) {
	data, err := os.ReadFile("../spec/testvectors/heights.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string
		Genesis *protocol.ExecutionHeight
		Start   [3]uint64
		Steps   []struct {
			Result   string
			Expected *[3]uint64
		}
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	results := map[string]protocol.CommitResult{
		"NORMAL": protocol.Normal, "NO_REVEAL": protocol.NoReveal, "INVALID_PAYLOAD": protocol.InvalidPayload,
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			parent := protocol.Heights{H: protocol.ConsensusHeight(tc.Start[0]), E: protocol.ExecutionHeight(tc.Start[2])}
			if tc.Genesis != nil {
				parent = protocol.Genesis(*tc.Genesis)
			}
			if got := coordinates(parent); got != tc.Start {
				t.Fatalf("start: got %v, want %v", got, tc.Start)
			}
			for i, step := range tc.Steps {
				next, err := parent.Next(results[step.Result])
				if step.Expected == nil {
					if !errors.Is(err, protocol.ErrHeightOverflow) {
						t.Fatalf("step %d %s: want overflow, got %v", i, step.Result, err)
					}
					continue
				}
				if err != nil || coordinates(next) != *step.Expected {
					t.Fatalf("step %d %s: got %v, %v; want %v", i, step.Result, coordinates(next), err, *step.Expected)
				}
				parent = next
			}
		})
	}
}

func TestUnknownCommitResult(t *testing.T) {
	if _, err := protocol.Genesis(0).Next(0); !errors.Is(err, protocol.ErrUnknownResult) {
		t.Fatalf("want unknown result, got %v", err)
	}
}

package protocol

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestPayloadVectors(t *testing.T) {
	data, err := os.ReadFile("../spec/testvectors/payload.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Auction, Candidate, Commitment string
		Sidecars                       []string
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	decode := func(s string) []byte {
		t.Helper()
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, tc := range cases {
		var sidecars []ObjectDescriptor
		for _, s := range tc.Sidecars {
			sidecars = append(sidecars, DescribeObject(2, NativeSSZ, decode(s)))
		}
		got := PayloadCommitment(Hash(decode(tc.Auction)), DescribeObject(CandidateObject, NativeSSZ, decode(tc.Candidate)), sidecars)
		if got != Hash(decode(tc.Commitment)) {
			t.Fatalf("commitment %x", got)
		}
	}
}

package storage

import (
	"testing"

	"github.com/ethereum/go-ethereum/ethdb/memorydb"
)

func TestDeliveryReceiptEncoding(t *testing.T) {
	for _, tc := range []struct {
		name    string
		row     []byte
		invalid bool
	}{
		{"absent", nil, false},
		{"empty judgment", []byte{19, 0, 0, 0, 0, 0, 0, 0}, false},
		{"truncated timestamp", []byte{19}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := memorydb.New()
			defer func() { _ = db.Close() }()
			if tc.row != nil {
				if err := db.Put(deliveryKey(1, 2), tc.row); err != nil {
					t.Fatal(err)
				}
			}
			at, input, err := ReceivedDelivery(db, 1, 2)
			if (err != nil) != tc.invalid {
				t.Fatalf("read: %v", err)
			}
			if !tc.invalid && ((input != nil) != (tc.row != nil) || len(input) != 0 || (tc.row != nil && at != 19)) {
				t.Fatalf("read at %d, input %#v", at, input)
			}
			count := 0
			for obs, err := range DeliveryHistory(db, 1) {
				count++
				if (err != nil) != tc.invalid {
					t.Fatalf("history: %v", err)
				}
				if err == nil && (obs.Round != 2 || obs.At != 19 || obs.Input == nil || len(obs.Input) != 0) {
					t.Fatalf("observation %+v", obs)
				}
			}
			if tc.row == nil && count != 0 || tc.row != nil && count != 1 {
				t.Fatalf("history returned %d entries", count)
			}
		})
	}
}

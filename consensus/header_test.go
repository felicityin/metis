package consensus

import "testing"

func TestReceiptTime(t *testing.T) {
	for _, tc := range []struct {
		received uint64
		accepted bool
	}{
		{98, false}, {99, true}, {100, true}, {103, true}, {104, false},
	} {
		if err := CheckReceiptTime(100, tc.received); (err == nil) != tc.accepted {
			t.Errorf("timestamp 100 received at %d: %v", tc.received, err)
		}
	}
}

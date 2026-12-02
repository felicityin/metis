package protocol

import (
	"math/big"
	"testing"
)

func TestPrice(t *testing.T) {
	tests := []struct {
		name       string
		p          DAParameters
		exec, blob *big.Int
		want       uint64
	}{
		{"round once", DAParameters{500000, 500000, 1000000, 0, 100}, big.NewInt(1), big.NewInt(1), 1},
		{"ceil", DAParameters{1, 1, 1, 0, 100}, big.NewInt(1), big.NewInt(0), 1},
		{"floor", DAParameters{1, 1, 1, 3, 100}, big.NewInt(1), big.NewInt(0), 3},
		{"wide before clamp", DAParameters{1, 1, 1, 0, 100}, new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(1), 100},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.p.Price(tc.exec, tc.blob); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}

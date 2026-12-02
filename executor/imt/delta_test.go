package imt

import "testing"

// A full historical prefix is certified by the ledger before the normal path starts.
func TestFixedDeltaWork(t *testing.T) {
	for _, base := range []uint64{1 << 16, 1 << 24, 1 << 31} {
		var full [Depth / TileHeight]uint64
		for i := range full {
			full[i] = (base >> (i * TileHeight)) / TileCapacity
		}
		lookups, emits := 0, 0
		err := WalkDelta(base+256, full, func(tile Tile) (bool, error) {
			lookups++
			old := (base >> tile.Level)
			return old/TileCapacity == tile.Index && uint16(old%TileCapacity) == tile.Width, nil
		}, func(Tile) error { emits++; return nil })
		if err != nil || lookups > len(full) || emits != 2 {
			t.Fatal(base, lookups, emits, err)
		}
	}
}

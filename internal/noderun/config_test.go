package noderun

import "testing"

func TestHistoryRetentionMode(t *testing.T) {
	zero := uint64(0)
	for _, tc := range []struct {
		name          string
		history       HistoryConfig
		mode          string
		witness, logs uint64
	}{
		{"member default", HistoryConfig{}, "archive", 0, 0},
		{"explicit archive", HistoryConfig{Mode: "archive"}, "archive", 0, 0},
		{"full defaults", HistoryConfig{Mode: "full"}, "full", 1024, 65536},
		{"full with explicit zero", HistoryConfig{Mode: "full", Witness: &zero, Logs: &zero}, "full", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{History: tc.history}
			got, err := cfg.retention()
			if err != nil || got.Mode != tc.mode || got.Witness != tc.witness || got.Logs != tc.logs {
				t.Fatalf("retention=%+v, want %s with %d Witness heights and %d log heights: %v",
					got, tc.mode, tc.witness, tc.logs, err)
			}
		})
	}
}

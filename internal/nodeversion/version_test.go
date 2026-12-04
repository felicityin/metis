package nodeversion

import (
	"runtime/debug"
	"testing"
)

func TestNodeVersion(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"tag", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: commit}}}, "metis-node v1.2.3 (commit " + commit + ")"},
		{"pseudo-version", &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261204000000-0123456789ab"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: commit}}}, "metis-node v0.0.0-20261204000000-0123456789ab (commit " + commit + ")"},
		{"dirty", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3+dirty"}, Settings: []debug.BuildSetting{{Key: "vcs.modified", Value: "true"}, {Key: "vcs.revision", Value: commit}}}, "metis-node v1.2.3+dirty (commit " + commit + ")"},
		{"module install", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, "metis-node v1.2.3"},
		{"revision only", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: commit}}}, "metis-node dev (commit " + commit + ")"},
		{"empty", &debug.BuildInfo{}, "metis-node dev"},
		{"missing", nil, "metis-node dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fromBuildInfo(tc.info).String(); got != tc.want {
				t.Fatalf("nodeVersion = %q, want %q", got, tc.want)
			}
		})
	}
}

package devnet

import (
	"context"
	"path/filepath"

	"github.com/metisl2/metis/internal/noderun"
	"github.com/metisl2/metis/internal/telemetry"
)

// Run translates the saved development topology and archive recipe into a node process.
func Run(ctx context.Context, dir, sourceDir, artifacts string, bootstrap uint64, obs telemetry.Config) error {
	cfg, err := readDevnetConfig(filepath.Join(dir, "network.json"), true)
	if err != nil {
		return err
	}
	cfg.Network, cfg.Artifacts = sourceDir, artifacts
	return noderun.RunMember(ctx, dir, noderun.MemberConfig{
		Config: cfg.Config, Role: memberRole(cfg), Public: cfg.Public, Gateways: cfg.Gateways, OperatorIndex: cfg.Index,
		FinalizedHistory: []string{filepath.Join(sourceDir, "1.history.json"), filepath.Join(sourceDir, "2.history.json")},
		Replay:           &noderun.ArchiveReplay{Directory: sourceDir, Through: bootstrap},
	}, obs)
}

func memberRole(c noderun.MemberFile) noderun.Role {
	switch {
	case c.Observer:
		return noderun.ObserverRole
	case c.Listen != "":
		return noderun.GatewayRole
	case c.Index == 0:
		return noderun.ValidatorRole
	default:
		return noderun.SequencerRole
	}
}

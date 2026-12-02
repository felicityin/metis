package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/ethereum/go-ethereum/common"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/cli"
	"github.com/metisl2/metis/internal/devnet"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source/checkpoint"
	metisnode "github.com/metisl2/metis/node"
	chainsnapshot "github.com/metisl2/metis/snapshot"
)

func snapshotCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "snapshot", Short: "Transfer a finalized state checkpoint offline", Args: cobra.NoArgs, RunE: cli.RequireSubcommand}
	// Cobra checks required persistent flags before RunE. Diagnose a missing
	// operation first, and leave flag validation to the selected operation.
	cmd.PreRunE = cli.RequireSubcommand
	dir := nodeDirFlag(cmd.PersistentFlags())
	var route, registration, evidence string
	var accepted, registered common.Hash
	cmd.PersistentFlags().StringVar(&route, "route", "", "locally approved settlement route JSON")
	cmd.PersistentFlags().TextVar(&accepted, "accepted-id", common.Hash{}, "selected finalized AcceptedID")
	cmd.PersistentFlags().TextVar(&registered, "checkpoint-id", common.Hash{}, "independently authenticated registry checkpoint ID")
	for _, name := range []string{"route", "accepted-id", "checkpoint-id"} {
		_ = cmd.MarkPersistentFlagRequired(name)
	}
	export := &cobra.Command{Use: "export SNAPSHOT.json", Args: cobra.ExactArgs(1), Short: "Export finalized state from an offline Archive"}
	export.Flags().StringVar(&registration, "registration", "", "registered checkpoint preimage JSON")
	export.Flags().StringVar(&evidence, "evidence", "", "accepted finality opening JSON")
	for _, name := range []string{"registration", "evidence"} {
		_ = export.MarkFlagRequired(name)
	}
	imp := &cobra.Command{Use: "import SNAPSHOT.json", Args: cobra.ExactArgs(1), Short: "Install a finalized snapshot into a fresh Full node"}
	run := func(c *cobra.Command, args []string) error {
		cfg, err := jsonfile.Read[devnet.NodeConfig](filepath.Join(*dir, "network.json"))
		if err != nil {
			return err
		}
		if c == export && cfg.Role != devnet.RoleArchive || c == imp && cfg.Role != devnet.RoleFull {
			return errors.New("snapshot operation incompatible with node role")
		}
		r, err := jsonfile.Read[checkpoint.AcceptedRoute](route)
		if err != nil {
			return err
		}
		trust := chainsnapshot.Trust{Route: r, RegisteredID: registered, AcceptedID: accepted}
		image, err := genesis.BuildInstalled(cfg.Network, cfg.Artifacts)
		if err != nil {
			return err
		}
		if c == imp {
			s, err := jsonfile.Read[chainsnapshot.Snapshot](args[0])
			if err != nil {
				return err
			}
			return metisnode.InstallSnapshot(*dir, image, &s, trust)
		}
		return exportSnapshot(c.Context(), *dir, args[0], image, trust, registration, evidence)
	}
	checkDir := requireNodeDir(dir)
	export.PreRunE, imp.PreRunE = checkDir, checkDir
	export.RunE, imp.RunE = run, run
	cmd.AddCommand(export, imp)
	return cmd
}

func exportSnapshot(ctx context.Context, dir, path string, image *genesis.Image, trust chainsnapshot.Trust, registration, evidence string) error {
	reg, err := jsonfile.Read[checkpoint.Registration](registration)
	if err != nil {
		return err
	}
	proof, err := jsonfile.Read[checkpoint.AcceptedEvidence](evidence)
	if err != nil {
		return err
	}
	n, err := metisnode.OpenNode(dir, image)
	if err != nil {
		return err
	}
	defer func() { _ = n.Close() }()
	s, err := n.ExportSnapshot(ctx, trust, reg, proof)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600) // #nosec G304 -- explicit operator-selected export path, created exclusively.
	if err != nil {
		return err
	}
	if err = errors.Join(json.NewEncoder(f).Encode(s), f.Close()); err != nil {
		_ = os.Remove(path)
	}
	return err
}

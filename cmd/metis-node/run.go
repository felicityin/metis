package main

import (
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/internal/devnet"
)

func runCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "run", Short: "Start the node", Args: cobra.NoArgs}
	dir := nodeDirFlag(cmd.Flags())
	cmd.PreRunE = requireNodeDir(dir)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return devnet.RunObserver(cmd.Context(), *dir)
	}
	return cmd
}

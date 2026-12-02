package main

import (
	"net/http"

	"github.com/spf13/cobra"
)

func statusCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "status", Short: "Show local sync status and common head", Args: cobra.NoArgs}
	dir := nodeDirFlag(cmd.Flags())
	cmd.PreRunE = requireNodeDir(dir)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return admin(cmd.Context(), cmd.OutOrStdout(), *dir, http.MethodGet, "/status")
	}
	return cmd
}

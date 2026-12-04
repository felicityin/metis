package main

import (
	"fmt"

	"github.com/metisl2/metis/internal/nodeversion"

	"github.com/spf13/cobra"
)

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the node version and Git commit",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), nodeversion.Current)
			return err
		},
	}
}

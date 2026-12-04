package main

import (
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/internal/noderun"
	"github.com/metisl2/metis/internal/telemetry"
)

func runCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "run", Short: "Start the node", Args: cobra.NoArgs}
	obs := observationFlags(cmd)
	dir := nodeDirFlag(cmd.Flags())
	readConfig := nodeConfigFlags(cmd, dir)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		dir, cfg, err := readConfig()
		if err != nil {
			return err
		}
		return noderun.RunObserver(cmd.Context(), dir, cfg, *obs)
	}
	return cmd
}

func observationFlags(cmd *cobra.Command) *telemetry.Config {
	var c telemetry.Config
	flags := cmd.Flags()
	flags.StringVar(&c.Format, "log-format", "text", "node log format (text or json)")
	flags.StringVar(&c.Level, "log-level", "info", "minimum node log level (debug, info, warn or error)")
	flags.StringVar(&c.Endpoint, "trace-endpoint", "", "OTLP/HTTP traces URL")
	flags.Float64Var(&c.SampleRatio, "trace-sample-ratio", 0.01, "fraction of local root traces to sample")
	return &c
}

package main

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/metisl2/metis/executor/indexer"
	"github.com/metisl2/metis/executor/publication"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/jsonfile"
)

func rebuildCommand() *cobra.Command {
	var config string
	cmd := &cobra.Command{Use: "rebuild-publication", Args: cobra.NoArgs, Short: "Rebuild object coverage and static discovery from retained completed publications", RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := jsonfile.Read[struct{ Proof *proofConfig }](config)
		if err != nil {
			return err
		}
		if cfg.Proof == nil {
			return errors.New("missing proof service configuration")
		}
		c := cfg.Proof
		image, err := genesis.BuildApproved(c.Network, c.Contracts)
		if err != nil {
			return err
		}
		index, err := indexer.OpenReadOnly(c.Database)
		if err != nil {
			return err
		}
		defer func() { _ = index.Close() }()
		stores, ledger, err := c.Stores.open(cmd.Context(), c.Database)
		if err != nil {
			return err
		}
		defer func() { _ = ledger.Close() }()
		return publication.Rebuild(cmd.Context(), index, ledger, stores, frozenRoute(c.routeWork(), image))
	}}
	cmd.Flags().StringVar(&config, "config", "", "Proof service configuration")
	_ = cmd.MarkFlagRequired("config")
	return cmd
}

package main

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/ethereum/go-ethereum/common"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/executor/indexer"
)

func refundCandidateCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "refund-candidate", Short: "Read an indexed terminal receipt and its original source envelope", Args: cobra.NoArgs}
	dir := cmd.Flags().String("datadir", "", "Executor index covering both chains")
	id := cmd.Flags().String("message-id", "", "bridge MessageID")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if *dir == "" || !common.IsHexHash(*id) {
			return errors.New("datadir and a 32-byte message-id required")
		}
		x, err := indexer.OpenReadOnly(*dir)
		if err != nil {
			return err
		}
		defer func() { _ = x.Close() }()
		c, err := x.RefundCandidate(common.HexToHash(*id))
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(c)
	}
	return cmd
}

func statusCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "status", Short: "Read durable progress of both indexers and Pebble disk usage", Args: cobra.NoArgs}
	dir := cmd.Flags().String("datadir", "", "Executor Pebble directory")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if *dir == "" {
			return errors.New("datadir required")
		}
		x, err := indexer.OpenReadOnly(*dir)
		if err != nil {
			return err
		}
		defer func() { _ = x.Close() }()
		status, err := x.Status()
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(status)
	}
	return cmd
}

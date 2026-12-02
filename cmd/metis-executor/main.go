// metis-executor indexes the verified node's installed M→E Outbox.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/ethereum/go-ethereum/rpc"
	"github.com/spf13/cobra"

	"github.com/metisl2/metis/executor/indexer"
	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/cli"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source"
)

func main() {
	root := &cobra.Command{Use: "metis-executor"}
	root.AddCommand(reserveCommand(), metisIndexCommand(), ethereumIndexCommand(), proofCommand(), refundCandidateCommand(), statusCommand(), rebuildCommand(), publishCommand(), transactionCommand(), serveCommand(), registrationCommand())
	cli.Execute(root)
}

func metisIndexCommand() *cobra.Command {
	sync := &cobra.Command{Use: "index", Short: "Index M→E receipts through the current CommonHead", Args: cobra.NoArgs}
	flags := sync.Flags()
	dir := flags.String("datadir", "", "Executor Pebble directory")
	url := flags.String("rpc", "", "verified Metis node RPC")
	archiveURL := flags.String("archive-rpc", "", "verified Archive RPC for missing block data")
	source := flags.String("network", "", "approved Genesis network directory")
	sync.RunE = func(cmd *cobra.Command, _ []string) error {
		if *dir == "" || *url == "" {
			return errors.New("datadir and rpc required")
		}
		image, err := genesis.BuildApproved(*source, "contracts/out")
		if err != nil {
			return err
		}
		client, err := rpc.DialContext(cmd.Context(), *url)
		if err != nil {
			return err
		}
		defer client.Close()
		var archive *rpc.Client
		if *archiveURL != "" {
			archive, err = rpc.DialContext(cmd.Context(), *archiveURL)
			if err != nil {
				return err
			}
			defer archive.Close()
		}
		x, err := indexer.Open(*dir)
		if err != nil {
			return err
		}
		defer func() { _ = x.Close() }()
		s, err := x.Sync(cmd.Context(), image, client, archive)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(s)
	}
	return sync
}

func ethereumIndexCommand() *cobra.Command {
	eth := &cobra.Command{Use: "index-ethereum", Short: "Index the Ethereum Outbox through verified Beacon finality", Args: cobra.NoArgs}
	ef := eth.Flags()
	ed := ef.String("datadir", "", "Executor Pebble directory")
	el := ef.String("execution", "", "archive Ethereum execution RPC")
	bn := ef.String("beacon", "", "Ethereum Beacon API")
	upgrades := ef.StringArray("deployment-upgrade", nil, "reviewed compatible Hub or Dispatcher deployment record, in activation order")
	through := ef.Uint64("through", 0, "wait for the verified index to cover this Ethereum height")
	es := ef.String("network", "", "approved Genesis network directory")
	eth.RunE = func(cmd *cobra.Command, _ []string) error {
		if *ed == "" || *el == "" || *bn == "" {
			return errors.New("datadir, execution and beacon required")
		}
		image, err := genesis.BuildApproved(*es, "contracts/out")
		if err != nil {
			return err
		}
		x, err := indexer.Open(*ed)
		if err != nil {
			return err
		}
		defer func() { _ = x.Close() }()
		if err = approveUpgrades(x, image, *upgrades); err != nil {
			return err
		}
		ref := l1source.Reference{BeaconURL: *bn, ExecutionURL: *el}
		return waitForEthereum(cmd.Context(), x, image, ref, *through)
	}
	return eth
}

func approveUpgrades(x *indexer.Index, image *genesis.Image, files []string) error {
	for _, file := range files {
		u, err := jsonfile.Read[indexer.DeploymentUpgrade](file)
		if err != nil {
			return err
		}
		if err = x.ApproveUpgrade(image, u); err != nil {
			return err
		}
	}
	return nil
}

func waitForEthereum(ctx context.Context, x *indexer.Index, image *genesis.Image, ref l1source.Reference, through uint64) error {
	for {
		s, err := x.SyncEthereum(ctx, image, ref)
		if err == nil && s.Number >= through {
			return json.NewEncoder(os.Stdout).Encode(s)
		}
		if err != nil && !errors.Is(err, l1source.ErrReferencePending) {
			return err
		}
		// A sub-quorum response or an earlier finalized head may be replaced at the next slot.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(image.SourceAuthority().SlotSeconds) * time.Second): // #nosec G115 -- Genesis validates slot duration before indexing.
		}
	}

}

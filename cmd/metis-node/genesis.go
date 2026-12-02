package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/metisl2/metis/genesis"
	"github.com/metisl2/metis/internal/cli"
	"github.com/metisl2/metis/internal/devnet"
	"github.com/metisl2/metis/internal/jsonfile"
	"github.com/metisl2/metis/l1source"
)

func systemAddresses(check bool) error {
	const target = "contracts/" + genesis.AddressSourcePath
	src := genesis.SolidityAddresses()
	if !check {
		return os.WriteFile(target, src, 0644) /* #nosec G306 -- tracked Solidity source */
	}
	got, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, src) {
		return errors.New("refresh Solidity bindings with: go run ./cmd/metis-node genesis system-addresses")
	}
	return nil
}

func genesisCommand() *cobra.Command {
	root := &cobra.Command{Use: "genesis", Short: "Build and verify authenticated Genesis data", Args: cobra.NoArgs, RunE: cli.RequireSubcommand}
	addresses := &cobra.Command{Use: "system-addresses", Short: "Write or verify Solidity system addresses", Args: cobra.NoArgs}
	check := addresses.Flags().Bool("check", false, "verify the Solidity address source")
	addresses.RunE = func(*cobra.Command, []string) error { return systemAddresses(*check) }
	root.AddCommand(addresses)
	var baseline, input, scheme, destination string
	migrate := &cobra.Command{Use: "import-migration-baseline", Short: "Rebuild the approved offline migrate baseline database", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ref, err := jsonfile.Read[genesis.MigrationBaseline](baseline)
		if err != nil {
			return err
		}
		stream, err := os.Open(input) // #nosec G304 -- the operator selects the local baseline stream.
		if err != nil {
			return err
		}
		return errors.Join(genesis.ImportMigrationBaseline(cmd.Context(), stream, ref, scheme, destination), stream.Close())
	}}
	migrate.Flags().StringVar(&baseline, "source-ref", "", "approved migration baseline JSON")
	migrate.Flags().StringVar(&input, "state", "", "migrate .l2state stream")
	migrate.Flags().StringVar(&destination, "output", "", "new offline database directory")
	migrate.Flags().StringVar(&scheme, "scheme", "path", "geth state scheme (path or hash)")
	for _, name := range []string{"source-ref", "state", "output"} {
		_ = migrate.MarkFlagRequired(name)
	}
	root.AddCommand(migrate)
	var candidate, output, contracts string
	publish := &cobra.Command{Use: "publish-migration", Args: cobra.NoArgs, Short: "Verify a sealed migration candidate and publish its network directory", RunE: func(cmd *cobra.Command, _ []string) error {
		return genesis.PublishMigration(candidate, output, contracts)
	}}
	publish.Flags().StringVar(&candidate, "network", "", "approved offline candidate directory")
	publish.Flags().StringVar(&output, "output", "", "new network directory")
	publish.Flags().StringVar(&contracts, "artifacts", devnet.DevelopmentArtifacts, "compiled Foundry artifacts")
	_ = publish.MarkFlagRequired("network")
	_ = publish.MarkFlagRequired("output")
	root.AddCommand(publish)
	for _, op := range []struct{ name, short string }{
		{"build", "Build Genesis commitments"}, {"code-hashes", "Export runtime code hashes from this Genesis"}, {"records", "Export Genesis records"}, {"source-profiles", "Export approved settlement source profile ranges"},
		{"authenticate", "Authenticate the Genesis L1 anchor"}, {"init", "Install approved Genesis databases"},
		{"verify", "Verify installed Genesis databases"},
	} {
		root.AddCommand(genesisOperation(op.name, op.short))
	}
	return root
}

type genesisInputs struct {
	network, artifacts, dir string
}

func genesisOperation(name, short string) *cobra.Command {
	var in genesisInputs
	cmd := &cobra.Command{Use: name, Short: short, Args: cobra.NoArgs, RunE: in.execute}
	flags := cmd.Flags()
	flags.StringVar(&in.network, "network", "", "Genesis network directory")
	_ = cmd.MarkFlagRequired("network")
	if name == "authenticate" {
		cmd.RunE = in.authenticate
	} else {
		flags.StringVar(&in.artifacts, "artifacts", devnet.DevelopmentArtifacts, "compiled Foundry artifacts")
	}
	if name == "init" || name == "verify" {
		flags.StringVar(&in.dir, "datadir", "", "parent of genesis databases")
		cmd.PreRunE = func(*cobra.Command, []string) error {
			if in.dir == "" {
				return errors.New("--datadir is required")
			}
			return nil
		}
	}
	return cmd
}
func (in *genesisInputs) authenticate(cmd *cobra.Command, _ []string) error {
	if in.network == "" {
		return errors.New("network directory required")
	}
	authority, err := jsonfile.Read[l1source.Authority](filepath.Join(in.network, "authority.json"))
	if err != nil {
		return err
	}
	evidence, err := jsonfile.Read[l1source.Evidence](filepath.Join(in.network, "evidence.json"))
	if err != nil {
		return err
	}
	anchor, err := l1source.Authenticate(authority, evidence)
	if err != nil {
		return err
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(anchor)
}

func (in *genesisInputs) execute(cmd *cobra.Command, _ []string) error {
	build := genesis.BuildApproved
	switch cmd.Name() {
	case "build":
		build = genesis.BuildNetwork
	}
	image, err := build(in.network, in.artifacts)
	if err != nil {
		return err
	}
	switch cmd.Name() {
	case "source-profiles":
		return json.NewEncoder(cmd.OutOrStdout()).Encode(image.SourceProfiles())
	case "code-hashes":
		hashes := map[string]string{}
		for address, hash := range image.CodeHashes() {
			hashes[address.Hex()] = hash.Hex()
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(hashes)
	case "records":
		return json.NewEncoder(cmd.OutOrStdout()).Encode(image.Records)
	case "build":
		return json.NewEncoder(cmd.OutOrStdout()).Encode(image.Commitments)
	}
	if cmd.Name() == "init" {
		return image.Install(in.dir)
	}
	return image.Verify(in.dir)
}

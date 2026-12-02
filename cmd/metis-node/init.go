package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/metisl2/metis/internal/devnet"
)

type initConfig struct {
	Dir string
	devnet.NodeConfig
}

func initCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "init", Short: "Initialize an independent node identity and configuration", Args: cobra.NoArgs}
	flags := cmd.Flags()
	configPath := flags.String("config", "", "JSON node initialization configuration")
	var defaults initConfig
	defaults.Artifacts = devnet.DevelopmentArtifacts
	defaults.AdminPort = 24910
	cfg := defaults
	overrides := []func(){
		bindInitFlag(flags, flags.StringVar, &cfg.Dir, "dir", "node data directory"),
		bindInitFlag(flags, flags.StringVar, &cfg.Role, "role", "full or archive"),
		bindInitFlag(flags, flags.StringVar, &cfg.Network, "network", "approved Genesis network directory"),
		bindInitFlag(flags, flags.StringVar, &cfg.Artifacts, "artifacts", "compiled contract artifacts"),
		bindInitFlag(flags, flags.StringVar, &cfg.Listen, "listen", "QUIC listen multiaddress"),
		bindInitFlag(flags, flags.StringVar, &cfg.Announce, "announce", "external QUIC multiaddress (defaults to listener addresses)"),
		bindInitFlag(flags, flags.IntVar, &cfg.AdminPort, "admin-port", "loopback management port"),
		bindInitFlag(flags, flags.StringArrayVar, &cfg.Seeds, "seed", "bootstrap multiaddress with PeerID (repeatable)"),
		bindInitFlag(flags, flags.StringArrayVar, &cfg.Archives, "archive", "preferred archive PeerID (repeatable)"),
		bindInitFlag(flags, flags.StringVar, &cfg.History.Mode, "history.mode", "history retention mode (full or archive, defaults by role)"),
		bindInitFlag(flags, flags.BoolVar, &cfg.History.DisableLogs, "history.logs.disable", "disable and delete the log search index"),
		bindInitFlag(flags, flags.Uint64Var, &cfg.History.Transactions, "history.transactions", "recent execution heights indexed by transaction hash (0 indexes all)"),
		bindInitFlag(flags, flags.StringVar, &cfg.History.FinalityEvidence, "history.finality-evidence", "settlement tracker's authenticated checkpoint evidence directory"),
		bindInitFlag(flags, flags.StringVar, &cfg.History.SettlementRoute, "history.settlement-route", "locally approved settlement route JSON"),
	}
	for _, window := range []struct {
		name, usage string
		value       **uint64
	}{
		{"history.witness", "recent consensus heights of Witnesses (0 disables automatic pruning)", &cfg.History.Witness},
		{"history.cl-state", "recent consensus heights of state (0 retains all)", &cfg.History.CLState},
		{"history.state", "recent execution heights of state and proofs (0 retains all)", &cfg.History.State},
		{"history.logs", "recent execution heights covered by the log search index (0 indexes all)", &cfg.History.Logs},
	} {
		value := flags.Uint64(window.name, 0, window.usage)
		overrides = append(overrides, func() {
			if flags.Changed(window.name) {
				*window.value = value
			}
		})
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		cfg = defaults
		if flags.Changed("config") {
			if err := readInitConfig(*configPath, &cfg); err != nil {
				return fmt.Errorf("read initialization config %q: %w", *configPath, err)
			}
		}
		for _, apply := range overrides {
			apply()
		}
		if err := checkNodeDir(cfg.Dir); err != nil {
			return err
		}
		id, err := devnet.InitObserver(cfg.Dir, cfg.NodeConfig)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), id)
		return err
	}
	return cmd
}

func bindInitFlag[T any](flags *pflag.FlagSet, register func(*T, string, T, string), field *T, name, usage string) func() {
	var value T
	register(&value, name, *field, usage)
	return func() {
		if flags.Changed(name) {
			*field = value
		}
	}
}

func readInitConfig(path string, cfg *initConfig) error {
	data, err := os.ReadFile(path) // #nosec G304 -- explicit operator-selected initialization config.
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&cfg); err != nil {
		return err
	}
	if cfg == nil {
		return errors.New("expected a JSON object")
	}
	var extra json.RawMessage
	if err = decoder.Decode(&extra); err == nil {
		return errors.New("expected a single JSON object")
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	return validateInitNulls(data, "", []string{"Seeds", "Archives"})
}

// The typed decoder already validates member names and types, but treats null as
// a no-op on value fields. Only the config's nullable lists and windows accept it.
func validateInitNulls(data []byte, prefix string, nullable []string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name, raw := range fields {
		switch raw[0] {
		case 'n':
			if !slices.ContainsFunc(nullable, func(field string) bool { return strings.EqualFold(name, field) }) {
				return fmt.Errorf("%s%s cannot be null", prefix, name)
			}
		case '{':
			if err := validateInitNulls(raw, name+".", []string{"Witness", "CLState", "State", "Logs"}); err != nil {
				return err
			}
		case '[':
			var entries []*string
			if err := json.Unmarshal(raw, &entries); err != nil {
				return err
			}
			if i := slices.Index(entries, nil); i >= 0 {
				return fmt.Errorf("%s%s[%d] cannot be null", prefix, name, i)
			}
		}
	}
	return nil
}

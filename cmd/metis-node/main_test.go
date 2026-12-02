package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPruneRejectsInvalidBoundsBeforeContactingNode(t *testing.T) {
	for _, args := range [][]string{nil, {"--from", "1"}, {"--to", "1"}, {"--from", "2", "--to", "1"}} {
		cmd := nodeCommand()
		cmd.SetArgs(append([]string{"prune", "--dir", filepath.Join(t.TempDir(), "absent")}, args...))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--from") {
			t.Fatalf("prune %v: %v", args, err)
		}
	}
}

func TestCommandGroupsRequireOperation(t *testing.T) {
	for _, group := range []string{"genesis", "devnet", "snapshot"} {
		for _, tc := range []struct {
			args []string
			want string
		}{
			{nil, "a subcommand is required"},
			{[]string{"missing"}, "unknown command"},
		} {
			cmd := nodeCommand()
			cmd.SetArgs(append([]string{group}, tc.args...))
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s %v: expected %q, got %v", group, tc.args, tc.want, err)
			}
		}
	}
}

func TestSnapshotRequiresMatchingRole(t *testing.T) {
	for _, tc := range []struct{ op, role string }{{"import", "archive"}, {"export", "full"}} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "network.json"), []byte(`{"Role":"`+tc.role+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		hash := "0x" + strings.Repeat("ab", 32)
		args := []string{"snapshot", "--dir", dir, tc.op, "snapshot.json", "--route", "route.json", "--accepted-id", hash, "--checkpoint-id", hash}
		if tc.op == "export" {
			args = append(args, "--registration", "registration.json", "--evidence", "evidence.json")
		}
		cmd := nodeCommand()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "incompatible with node role") {
			t.Fatalf("%s in %s: %v", tc.op, tc.role, err)
		}
	}
}

func TestHistoryModeCLI(t *testing.T) {
	for _, tc := range []struct {
		name, role, mode string
		extra            []string
		want             string
	}{
		{name: "full defaults", role: "full"},
		{name: "archive retention on Full", role: "full", mode: "archive", extra: []string{"--history.logs", "50"}},
		{name: "archive node", role: "archive", mode: "archive"},
		{name: "unsupported", role: "full", mode: "invalid", want: "history.mode must be full or archive"},
		{name: "archive source cannot expire state", role: "archive", mode: "full", want: "requires the Full network role"},
		{name: "archive mode preserves witnesses", role: "full", mode: "archive", extra: []string{"--history.witness", "1"}, want: "requires full Witness and state retention"},
		{name: "execution scheme selector removed", role: "full", extra: []string{"--state.scheme", "hash"}, want: "unknown flag: --state.scheme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "node")
			args := []string{"init", "--dir", dir, "--role", tc.role, "--listen", "/ip4/127.0.0.1/udp/0/quic-v1", "--network", "."}
			if tc.mode != "" {
				args = append(args, "--history.mode", tc.mode)
			}
			cmd := nodeCommand()
			cmd.SetArgs(append(args, tc.extra...))
			err := cmd.Execute()
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "network.json"))
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				History struct {
					Mode string
					Logs *uint64
				}
			}
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			if cfg.History.Mode != tc.mode {
				t.Fatalf("saved history mode %q, want %q", cfg.History.Mode, tc.mode)
			}
			if tc.name == "archive retention on Full" && (cfg.History.Logs == nil || *cfg.History.Logs != 50) {
				t.Fatal("lost archive log index override")
			}
		})
	}
}

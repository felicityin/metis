package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCommandExit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		group   bool
		args    []string
		code    int
		message string
	}{
		{"missing operation", true, []string{}, 1, "subcommand"},
		{"unknown operation", true, []string{"missing"}, 1, "unknown command"},
		{"group flag error", true, []string{"work", "--bad"}, 1, "unknown flag"},
		{"unknown help topic", true, []string{"help", "missing"}, 1, "unknown command"},
		{"extra help topic", true, []string{"help", "work", "missing"}, 1, "unknown command"},
		{"group help", true, []string{"--help"}, 0, "Usage:"},
		{"operation help", true, []string{"help", "work"}, 0, "Usage:"},
		{"flat flag error", false, []string{"--bad"}, 2, "unknown flag"},
		{"flat business error", false, []string{}, 1, "operation failed"},
		{"flat help", false, []string{"--help"}, 0, "Usage:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := &cobra.Command{Use: "work", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return errors.New("operation failed") }}
			root := op
			if tc.group {
				root = &cobra.Command{Use: "tool"}
				root.AddCommand(op)
			}
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(tc.args)
			code := exitCode(root)
			result, other := stderr.String(), stdout.String()
			if tc.code == 0 {
				result, other = other, result
			}
			if code != tc.code || !strings.Contains(result, tc.message) || other != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

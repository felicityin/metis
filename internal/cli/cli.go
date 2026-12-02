// Package cli runs the repository's Cobra commands with a common exit convention.
package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func Execute(root *cobra.Command) {
	if code := exitCode(root); code != 0 {
		os.Exit(code)
	}
}

// RequireSubcommand reports an incomplete invocation of a command group.
func RequireSubcommand(*cobra.Command, []string) error {
	return errors.New("a subcommand is required; use --help to list commands")
}

func exitCode(root *cobra.Command) int {
	root.SilenceUsage = true
	failure := 1
	if root.HasSubCommands() {
		root.RunE = RequireSubcommand
		// Cobra's default help command prints unknown topics but returns success.
		root.InitDefaultHelpCmd()
		help, _, _ := root.Find([]string{"help"})
		help.Args = func(_ *cobra.Command, args []string) error {
			cmd, rest, err := root.Find(args)
			if err != nil {
				return err
			}
			if len(rest) > 0 {
				return fmt.Errorf("unknown command %q for %q", rest[0], cmd.CommandPath())
			}
			return nil
		}
	} else {
		// The original flat tools used flag.ExitOnError for parse failures.
		root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { failure = 2; return err })
	}
	if err := root.Execute(); err != nil {
		return failure
	}
	return 0
}

package main

import (
	"bytes"
	"testing"

	"github.com/metisl2/metis/internal/nodeversion"
)

func TestVersionCommand(t *testing.T) {
	cmd := nodeCommand()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), nodeversion.Current.String()+"\n"; got != want {
		t.Fatalf("version output = %q, want %q", got, want)
	}
}

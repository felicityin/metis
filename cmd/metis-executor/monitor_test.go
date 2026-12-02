package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2"

	"github.com/metisl2/metis/executor/indexer"
	"github.com/metisl2/metis/executor/publication"
	"github.com/metisl2/metis/internal/jsonfile"
)

func TestProofMonitorPublishesWholeCycles(t *testing.T) {
	c := proofConfig{Database: filepath.Join(t.TempDir(), "index")}
	db, err := indexer.Open(c.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var monitor proofMonitor
	monitor.synced()
	fail := errors.New("archive unavailable")
	if err = monitor.write(c, db, fail); err != nil {
		t.Fatal(err)
	}
	path := c.Database + ".status.json"
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	if err = monitor.write(c, db, nil); err != nil {
		t.Fatal(err)
	}
	previous, err := old.Stat()
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(previous, current) {
		t.Fatal("status modified in place")
	}
	var before proofMonitor
	if err = json.NewDecoder(old).Decode(&before); err != nil {
		t.Fatal(err)
	}
	after, err := jsonfile.Read[proofMonitor](path)
	if err != nil {
		t.Fatal(err)
	}
	if before.LastError != fail.Error() || after.LastError != "" || before.LastSuccessfulSync == nil || after.LastSuccessfulSync == nil || !before.LastSuccessfulSync.Equal(*after.LastSuccessfulSync) || after.UpdatedAt.Before(before.UpdatedAt) || after.DiskBytes == 0 {
		t.Fatal(before, after)
	}
}

func TestStalledPrimaryDoesNotSuppressPublicationIntake(t *testing.T) {
	release := make(chan struct{})
	source := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer source.Close()
	defer close(release)
	dir := t.TempDir()
	c := proofConfig{Database: filepath.Join(dir, "index"), Inbox: filepath.Join(dir, "inbox"), RPC: source.URL, workTimeout: time.Second}
	if err := os.Mkdir(c.Inbox, 0700); err != nil {
		t.Fatal(err)
	}
	// The malformed notification must be diagnosed even while the source stalls.
	if err := os.WriteFile(filepath.Join(c.Inbox, "queued.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	x, err := indexer.Open(c.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	ledger, err := pebble.Open(filepath.Join(dir, "ledger"), &pebble.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ledger.Close() }()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	m := proofMonitor{}
	err = proofCycle(ctx, c, x, ledger, nil, [2]publication.Store{}, &m)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "publication intake queued.json") || ctx.Err() != nil || m.LastSuccessfulSync != nil {
		t.Fatalf("stalled source suppressed intake or advanced success time: %v", err)
	}
}

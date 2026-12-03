package p2p

import (
	"bufio"
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/metisl2/metis/protocol"

	"github.com/libp2p/go-libp2p/core/network"
)

type probeTestStream struct {
	network.Stream
	conn net.Conn
}

func (s probeTestStream) Scope() network.StreamScope { return nil }
func (s probeTestStream) Read(p []byte) (int, error) { return s.conn.Read(p) }
func (s probeTestStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return s.conn.Write(p)
}

func TestClosingProbeRetainsQueuedReveal(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	deadline := time.Now().Add(5 * time.Second)
	if err := a.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := b.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	candidates := make(chan []byte, 1)
	served := make(chan error, 1)
	go func() { served <- serveReveals(t.Context(), probeTestStream{conn: a}, bufio.NewReader(a), candidates) }()
	reader := bufio.NewReader(b)
	if _, err := readFrame(reader, responseFrame, 0, false); err != nil {
		t.Fatal(err)
	}
	// The candidate becomes available while the outstanding probe owns the stream.
	original := []byte("complete selected candidate")
	candidates <- original
	if err := probeCircuit(probeTestStream{conn: b}, reader); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var window protocol.CircuitWindow
	var received []byte
	err := closeWindow(probeTestStream{conn: b}, reader, now, now, &window, func(read func() ([]byte, error)) error {
		var err error
		received, err = read()
		return err
	})
	if err != nil || window.ClosedNanos != 0 || !bytes.Equal(received, original) {
		t.Fatalf("closing handoff: candidate %x, closed %d, err %v", received, window.ClosedNanos, err)
	}
	if err := <-served; err != nil {
		t.Fatal("queued reveal was not acknowledged", err)
	}
}

func TestProbeMeasurements(t *testing.T) {
	start := time.Now()
	var window protocol.CircuitWindow
	observeInterval(&window, start, start.Add(500*time.Millisecond+1))
	observeInterval(&window, start.Add(time.Second), start)
	if window.MaxGapNanos != uint64(500*time.Millisecond+1) || !window.ClockRollback {
		t.Fatalf("lost long interval or rollback: %+v", window)
	}
}

package node

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/metisl2/metis/internal/telemetry"
	"github.com/metisl2/metis/internal/testgenesis"
	"github.com/metisl2/metis/protocol"
	"github.com/metisl2/metis/storage"
)

func TestTelemetrySignedAndInstalled(t *testing.T) {
	img := testgenesis.Approved(t)
	n := installed(t, t.TempDir(), img)
	v := validatorSigner(t, t.TempDir(), 1)
	s := sequencerSigner(t, t.TempDir(), 2)
	defer func() {
		if err := errors.Join(n.Close(), v.Close(), s.Close()); err != nil {
			t.Error(err)
		}
	}()
	metrics, err := telemetry.New(t.Context(), telemetry.Config{}, "validator", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx := metrics.Context(t.Context())
	clock := testClock(n.Head().Time)
	raw, err := n.Produce(ctx, &clock, v, s, protocol.Input{BidGwei: 20})
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := n.RecoverResult(ctx, v)
	if err != nil || !bytes.Equal(raw, recovered) {
		t.Fatal("signed record recovery", err)
	}
	if testutil.ToFloat64(metrics.Signed.WithLabelValues("normal")) != 1 || testutil.CollectAndCount(metrics.Installed) != 0 || testutil.CollectAndCount(metrics.LastAdvance) != 0 {
		t.Fatal("signature recovery advanced or recounted a result")
	}
	if _, err = n.ReplayBundle(ctx, storage.ReplayBundle{Record: raw}, nil, nil); err == nil {
		t.Fatal("missing witness accepted")
	}
	if testutil.CollectAndCount(metrics.Installed) != 0 {
		t.Fatal("failed replay counted as installed")
	}
	for range 2 {
		if err = n.Import(ctx, raw); err != nil {
			t.Fatal(err)
		}
	}
	if testutil.ToFloat64(metrics.Installed.WithLabelValues("normal")) != 1 || testutil.ToFloat64(metrics.Publications.WithLabelValues("inherit")) != 1 || testutil.CollectAndCount(metrics.LastAdvance) != 1 {
		t.Fatal("installation telemetry differs from the one committed height")
	}
}

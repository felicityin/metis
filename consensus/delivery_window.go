package consensus

import (
	"time"

	"github.com/metisl2/metis/protocol"
)

const minimumNoticeLead = 500 * time.Millisecond
const maximumProbeGap = 500 * time.Millisecond

// coversDeliveryWindow applies the local absence policy to a single stream's
// measurements. Service duration uses the monotonic clock, deadlines use Unix time.
func coversDeliveryWindow(w *protocol.CircuitWindow, authorized, start, end, at uint64) bool {
	const second = uint64(time.Second)
	if len(w.Gateway) == 0 || len(w.Winner) == 0 || w.Probes == 0 || w.ClockRollback || w.MaxGapNanos > uint64(maximumProbeGap) {
		return false
	}
	if w.SentNanos > w.ReadyNanos || w.ReadyNanos/second != authorized || w.ClosedNanos/second <= end || w.ClosedNanos/second > at {
		return false
	}
	if start > authorized && start*second-w.ReadyNanos < uint64(minimumNoticeLead) {
		return false
	}
	return w.ElapsedNanos/second >= end-start
}

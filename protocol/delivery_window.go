package protocol

import "github.com/ethereum/go-ethereum/common"

// CircuitWindow records local measurements from one authenticated delivery stream.
// ClosedNanos is set only after the peer returns an empty closing frame.
type CircuitWindow struct {
	Gateway, Winner                    []byte `ssz-max:"128"`
	SentNanos, ReadyNanos, ClosedNanos uint64
	MaxGapNanos, ElapsedNanos, Probes  uint64
	ClockRollback                      bool
}

// CircuitJudgment binds local delivery measurements to the signed auction and recovery round.
type CircuitJudgment struct {
	Auction, Selection common.Hash
	Recovery           DecisionRecovery
	Window             CircuitWindow
}

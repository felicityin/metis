package devnet

import (
	"context"
	"errors"
	"time"
)

const (
	historyFull    = "full"
	historyArchive = "archive"

	defaultWitnessHistory = 1024
	defaultCLStateHistory = 2048
	defaultELStateHistory = 1024
	defaultLogHistory     = 65536
	historyRetryInterval  = 30 * time.Second
)

type HistoryConfig struct {
	Mode             string  `json:",omitempty"`
	Witness          *uint64 `json:",omitempty"`
	CLState          *uint64 `json:",omitempty"`
	State            *uint64 `json:",omitempty"`
	Logs             *uint64 `json:",omitempty"`
	DisableLogs      bool    `json:",omitempty"`
	Transactions     uint64  `json:",omitempty"`
	FinalityEvidence string  `json:",omitempty"`
	SettlementRoute  string  `json:",omitempty"`
}

type historySettings struct {
	Mode                                        string
	Witness, CLState, State, Logs, Transactions uint64
	DisableLogs                                 bool
	FinalityEvidence, SettlementRoute           string
}

func (c NodeConfig) retention() (historySettings, error) {
	mode := c.History.Mode
	if mode == "" {
		mode = historyArchive
		if c.Role == RoleFull {
			mode = historyFull
		}
	}
	if mode != historyFull && mode != historyArchive {
		return historySettings{}, errors.New("history.mode must be full or archive")
	}
	if mode == historyFull && c.Role != RoleFull {
		return historySettings{}, errors.New("full history mode requires the Full network role")
	}
	h := historySettings{Mode: mode, DisableLogs: c.History.DisableLogs, Transactions: c.History.Transactions,
		FinalityEvidence: c.History.FinalityEvidence, SettlementRoute: c.History.SettlementRoute}
	if mode == historyFull {
		h.Witness, h.CLState, h.State, h.Logs = defaultWitnessHistory, defaultCLStateHistory, defaultELStateHistory, defaultLogHistory
	}
	for _, value := range []struct {
		configured *uint64
		effective  *uint64
	}{{c.History.Witness, &h.Witness}, {c.History.CLState, &h.CLState},
		{c.History.State, &h.State}, {c.History.Logs, &h.Logs}} {
		if value.configured != nil {
			*value.effective = *value.configured
		}
	}
	if mode == historyArchive && (h.Witness != 0 || h.CLState != 0 || h.State != 0) {
		return h, errors.New("archive history mode requires full Witness and state retention")
	}
	if (h.CLState == 0) != (h.State == 0) {
		return h, errors.New("state pruning requires two positive CL/EL windows")
	}
	if (h.FinalityEvidence == "") != (h.SettlementRoute == "") {
		return h, errors.New("state pruning requires both finality evidence and settlement route paths")
	}
	return h, nil
}

func (s *service) signalHistory() {
	select {
	case s.historyWake <- struct{}{}:
	default:
	}
}

func (s *service) maintainHistory(ctx context.Context) {
	ticker := time.NewTicker(historyRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.historyWake:
		}
		s.mu.Lock()
		more, err := s.node.MaintainTransactionIndex(s.retention.Transactions)
		s.historyStatus.IndexError = errorText(err)
		s.mu.Unlock()
		if more && err == nil {
			s.signalHistory()
		}
		if s.retention.Witness > 0 {
			s.autoPruneWitnesses(ctx)
		}
		if s.retention.CLState > 0 {
			err := s.maintainState(ctx)
			s.mu.Lock()
			s.historyStatus.StateWaiting = errorText(err)
			s.mu.Unlock()
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type historyProgress struct {
	IndexError, WitnessWaiting, StateWaiting string
}

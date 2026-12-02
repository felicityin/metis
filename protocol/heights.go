// Package protocol implements native Metis protocol rules.
package protocol

import (
	"errors"
	"math"
)

type ConsensusHeight uint64
type ExecutionHeight uint64

type Heights struct {
	H ConsensusHeight
	E ExecutionHeight
}

func Genesis(g ExecutionHeight) Heights {
	return Heights{E: g}
}

func (p Heights) SlotNumber() ConsensusHeight {
	return p.H
}

// CommitResult identifies a committed outcome in memory.
type CommitResult uint8

const (
	Normal CommitResult = iota + 1
	NoReveal
	InvalidPayload
)

var (
	ErrHeightOverflow = errors.New("height overflow")
	ErrUnknownResult  = errors.New("unknown commit result")
)

// Next returns the heights after committing result on top of p.
func (p Heights) Next(result CommitResult) (Heights, error) {
	switch result {
	case Normal:
		if p.E == math.MaxUint64 {
			return Heights{}, ErrHeightOverflow
		}
		p.E++
	case NoReveal, InvalidPayload:
		// Consensus-only blocks retain the latest execution height.
	default:
		return Heights{}, ErrUnknownResult
	}
	if p.H == math.MaxUint64 {
		return Heights{}, ErrHeightOverflow
	}
	p.H++
	return p, nil
}

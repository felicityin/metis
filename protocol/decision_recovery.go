package protocol

import (
	"errors"

	dynssz "github.com/pk910/dynamic-ssz"
)

// DecisionRecovery contains the two recovery fields shared by all final result bodies.
type DecisionRecovery struct {
	DecisionRecoveryRound uint64
	ActualRecoveryNotice  *SignedRecoveryNotice
}

type noticeOption = dynssz.Union[struct {
	None   dynssz.None
	Notice SignedRecoveryNotice
}]

type decisionRecoveryFields struct {
	DecisionRecoveryRound uint64
	ActualRecoveryNotice  noticeOption
}

var ErrDecisionRecovery = errors.New("round zero requires no notice; a positive round requires a notice of the same round")

func (d DecisionRecovery) validate() error {
	if d.ActualRecoveryNotice == nil {
		if d.DecisionRecoveryRound == 0 {
			return nil
		}
	} else if d.DecisionRecoveryRound != 0 && d.ActualRecoveryNotice.Notice.RecoveryRound == d.DecisionRecoveryRound {
		return nil
	}
	return ErrDecisionRecovery
}

func (d DecisionRecovery) fields() (decisionRecoveryFields, error) {
	if err := d.validate(); err != nil {
		return decisionRecoveryFields{}, err
	}
	f := decisionRecoveryFields{DecisionRecoveryRound: d.DecisionRecoveryRound}
	if d.ActualRecoveryNotice != nil {
		f.ActualRecoveryNotice = noticeOption{Variant: 1, Data: *d.ActualRecoveryNotice}
	}
	return f, nil
}

func (d DecisionRecovery) MarshalSSZ() ([]byte, error) {
	f, err := d.fields()
	if err != nil {
		return nil, err
	}
	return sszCodec.MarshalSSZ(&f)
}

func (d DecisionRecovery) HashTreeRoot() ([32]byte, error) {
	f, err := d.fields()
	if err != nil {
		return [32]byte{}, err
	}
	return sszCodec.HashTreeRoot(&f)
}

func (d *DecisionRecovery) UnmarshalSSZ(input []byte) error {
	var f decisionRecoveryFields
	if err := sszCodec.UnmarshalSSZ(&f, input); err != nil {
		return err
	}
	next := DecisionRecovery{DecisionRecoveryRound: f.DecisionRecoveryRound}
	if f.ActualRecoveryNotice.Variant == 1 {
		notice := f.ActualRecoveryNotice.Data.(SignedRecoveryNotice)
		next.ActualRecoveryNotice = &notice
	}
	if err := next.validate(); err != nil {
		return err
	}
	*d = next
	return nil
}

// SizeSSZ lets dynamic-ssz size the union before marshaling this value or a parent.
func (d DecisionRecovery) SizeSSZ() int {
	f, err := d.fields()
	if err != nil {
		return 0
	}
	size, err := sszCodec.SizeSSZ(&f)
	if err != nil {
		return 0
	}
	return size
}

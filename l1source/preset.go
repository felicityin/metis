package l1source

import (
	"encoding/json"
	"errors"
	"sync"

	"github.com/ethereum/go-ethereum/beacon/params"
	"github.com/ethpandaops/eth-beacon-genesis/beaconconfig/presets"
	dynssz "github.com/pk910/dynamic-ssz"
	"gopkg.in/yaml.v3"
)

// Preset is fixed by the trusted network. Archives predating this field used mainnet.
type Preset string

const (
	Mainnet Preset = "mainnet"
	Minimal Preset = "minimal"
)

func (p Preset) Valid() bool { return p == "" || p == Mainnet || p == Minimal }
func (p Preset) SlotsPerEpoch() uint64 {
	if p == Minimal {
		return 8
	}
	return params.EpochLength
}
func (p Preset) HistoricalSlots() uint64 {
	if p == Minimal {
		return 64
	}
	return 8192
}
func (p Preset) period(slot uint64) uint64 {
	if p == Minimal {
		return slot / (8 * p.SlotsPerEpoch())
	}
	return slot / params.SyncPeriodLength
}
func (p Preset) committeeSize() int {
	if p == Minimal {
		return 32
	}
	return params.SyncCommitteeSize
}

func (p *Preset) UnmarshalJSON(raw []byte) error {
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return err
	}
	value := Preset(name)
	if value != Mainnet && value != Minimal {
		return errors.New("unknown Beacon preset")
	}
	*p = value
	return nil
}

var mainnetSSZ = dynssz.NewDynSsz(nil)

var minimalSSZ = sync.OnceValues(func() (*dynssz.DynSsz, error) {
	raw, err := presets.PresetsFS.ReadFile("minimal.yaml")
	if err != nil {
		return nil, err
	}
	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	return dynssz.NewDynSsz(values), nil
})

func (p Preset) SSZ() (*dynssz.DynSsz, error) {
	if p == Minimal {
		return minimalSSZ()
	}
	return mainnetSSZ, nil
}

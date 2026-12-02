package execution

import (
	"encoding/json"
	"math/big"
	"testing"
)

func TestVaultFlowQuantities(t *testing.T) {
	var source VaultFlow
	source.Fees.Lsh(big.NewInt(1), 180)
	wire, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	var flow VaultFlow
	if err := json.Unmarshal(wire, &flow); err != nil || flow.Fees.Cmp(&source.Fees) != 0 {
		t.Fatalf("fee round trip: %s %v", &flow.Fees, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(wire, &fields); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []json.RawMessage{nil, []byte("null"), []byte(`"0x00"`)} {
		if bad == nil {
			delete(fields, "Fees")
		} else {
			fields["Fees"] = bad
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &flow); err == nil || flow.Fees.Cmp(&source.Fees) != 0 {
			t.Fatalf("invalid fees %s accepted or replaced prior value", bad)
		}
	}
}

package protocol

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

func TestHubPrefixVectors(t *testing.T) {
	f, err := os.Open("../spec/testvectors/hub-prefix.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := z.Close(); err != nil {
			t.Error(err)
		}
	}()
	var rows []struct {
		Name, Error string
		Data        hexutil.Bytes
	}
	if err = json.NewDecoder(z).Decode(&rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			got, err := DecodeRequestPrefix(row.Data, 0)
			if row.Error != "" {
				if err == nil || err.Error() != row.Error {
					t.Fatalf("got %v, want %s", err, row.Error)
				}
				return
			}
			if err != nil || len(got) != 1 || got[0].Sequence != 1 || got[0].Kind != TopUp || got[0].GweiAmount != 100 {
				t.Fatal("valid top-up", err)
			}
		})
	}
}

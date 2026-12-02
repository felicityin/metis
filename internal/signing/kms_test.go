package signing

import (
	"encoding/asn1"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func TestEthereumSignature(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	hash := crypto.Keccak256Hash([]byte("digest"))
	addr := crypto.PubkeyToAddress(key.PublicKey)
	sig, err := crypto.Sign(hash[:], key)
	if err != nil {
		t.Fatal(err)
	}
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64])
	for _, scalar := range []*big.Int{s, new(big.Int).Sub(crypto.S256().Params().N, s)} {
		der, err := asn1.Marshal(struct{ R, S *big.Int }{r, scalar})
		if err != nil {
			t.Fatal(err)
		}
		got, err := ethereumSignature(der, hash, addr)
		if err != nil || string(got) != string(sig) {
			t.Fatal("DER normalization", err)
		}
		if _, err := ethereumSignature(append(der, 0), hash, addr); err == nil {
			t.Fatal("accepted trailing data")
		}
	}
}

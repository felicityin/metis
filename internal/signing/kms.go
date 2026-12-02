// Package signing provides recoverable secp256k1 digest signatures.
package signing

import (
	"bytes"
	"context"
	"encoding/asn1"
	"errors"
	"math/big"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// KMS binds an immutable signing key and expected Ethereum address at startup.
type KMS struct {
	client  *kms.Client
	keyARN  string
	address common.Address
}

func OpenKMS(ctx context.Context, keyARN string, address common.Address, options ...func(*config.LoadOptions) error) (*KMS, error) {
	id, err := arn.Parse(keyARN)
	if err != nil || id.Region == "" || id.AccountID == "" || id.Service != "kms" || !strings.HasPrefix(id.Resource, "key/") {
		return nil, errors.New("expected an immutable KMS key ARN")
	}
	cfg, err := config.LoadDefaultConfig(ctx, append(options, config.WithRegion(id.Region))...)
	if err != nil {
		return nil, err
	}
	client := kms.NewFromConfig(cfg)
	pub, err := client.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: aws.String(keyARN)})
	if err != nil {
		return nil, err
	}
	if aws.ToString(pub.KeyId) != keyARN || pub.KeySpec != kmstypes.KeySpecEccSecgP256k1 || pub.KeyUsage != kmstypes.KeyUsageTypeSignVerify || !slices.Contains(pub.SigningAlgorithms, kmstypes.SigningAlgorithmSpecEcdsaSha256) {
		return nil, errors.New("KMS key metadata differs from signing profile")
	}
	var spki struct {
		Algorithm struct{ Type, Curve asn1.ObjectIdentifier }
		Key       asn1.BitString
	}
	rest, err := asn1.Unmarshal(pub.PublicKey, &spki)
	if err != nil || len(rest) != 0 || !spki.Algorithm.Type.Equal(asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}) || !spki.Algorithm.Curve.Equal(asn1.ObjectIdentifier{1, 3, 132, 0, 10}) || spki.Key.BitLength != 65*8 {
		return nil, errors.New("invalid secp256k1 subject public key")
	}
	key, err := crypto.UnmarshalPubkey(spki.Key.Bytes)
	if err != nil || crypto.PubkeyToAddress(*key) != address {
		return nil, errors.New("KMS public key does not match configured sender")
	}
	return &KMS{client, keyARN, address}, nil
}

func (k *KMS) SignDigest(ctx context.Context, hash common.Hash) ([65]byte, error) {
	result, err := k.client.Sign(ctx, &kms.SignInput{KeyId: aws.String(k.keyARN), Message: hash[:], MessageType: kmstypes.MessageTypeDigest, SigningAlgorithm: kmstypes.SigningAlgorithmSpecEcdsaSha256})
	if err != nil {
		return [65]byte{}, err
	}
	if aws.ToString(result.KeyId) != k.keyARN || result.SigningAlgorithm != kmstypes.SigningAlgorithmSpecEcdsaSha256 {
		return [65]byte{}, errors.New("unexpected KMS signing key or algorithm")
	}
	sig, err := ethereumSignature(result.Signature, hash, k.address)
	if err != nil {
		return [65]byte{}, err
	}
	return [65]byte(sig), nil
}

func ethereumSignature(der []byte, digest common.Hash, addr common.Address) ([]byte, error) {
	var rs struct{ R, S *big.Int }
	rest, err := asn1.Unmarshal(der, &rs)
	if err != nil || len(rest) != 0 || rs.R == nil || rs.S == nil || !crypto.ValidateSignatureValues(0, rs.R, rs.S, false) {
		return nil, errors.New("invalid KMS signature")
	}
	canonical, err := asn1.Marshal(rs)
	if err != nil || !bytes.Equal(der, canonical) {
		return nil, errors.New("noncanonical DER signature")
	}
	if !crypto.ValidateSignatureValues(0, rs.R, rs.S, true) {
		rs.S.Sub(crypto.S256().Params().N, rs.S)
	}
	sig := make([]byte, crypto.SignatureLength)
	rs.R.FillBytes(sig[:32])
	rs.S.FillBytes(sig[32:64])
	for parity := range byte(2) {
		sig[crypto.RecoveryIDOffset] = parity
		key, err := crypto.SigToPub(digest[:], sig)
		if err == nil && crypto.PubkeyToAddress(*key) == addr {
			return sig, nil
		}
	}
	return nil, errors.New("KMS signature does not recover configured sender")
}

func (k *KMS) Address() common.Address { return k.address }

func (k *KMS) KeyID() string { return k.keyARN }

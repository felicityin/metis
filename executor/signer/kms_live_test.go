package signer

import (
	"context"
	"errors"
	"flag"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/metisl2/metis/internal/signing"
)

var (
	liveKey        = flag.String("key-arn", "", "existing AWS KMS signing key")
	liveSender     = flag.String("sender", "", "expected Ethereum sender")
	allowedProfile = flag.String("sign-profile", "", "AWS profile authorized to sign")
	deniedProfile  = flag.String("read-profile", "", "AWS profile allowed GetPublicKey and denied Sign")
)

func openProfileKey(ctx context.Context, profile, keyARN string, sender common.Address) (*signing.KMS, error) {
	return signing.OpenKMS(ctx, keyARN, sender, config.WithSharedConfigProfile(profile))
}

// Exercise two real IAM identities against the same key. Inclusion uses the
// pinned geth backend so the acceptance run needs no funded public account.
func TestAWSKMSSigningRoles(t *testing.T) {
	if *liveKey == "" && *liveSender == "" && *allowedProfile == "" && *deniedProfile == "" {
		t.Skip("requires a KMS key and two AWS profiles")
	}
	id, err := arn.Parse(*liveKey)
	if err != nil || id.Region == "" || !common.IsHexAddress(*liveSender) || *allowedProfile == "" || *deniedProfile == "" || *allowedProfile == *deniedProfile {
		t.Fatal("supply a regional key ARN, sender and two distinct AWS profiles")
	}
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "true")
	sender := common.HexToAddress(*liveSender)
	open := func(profile string) Transaction {
		t.Helper()
		k, err := openProfileKey(t.Context(), profile, *liveKey, sender)
		if err != nil {
			t.Fatal(err)
		}
		return Transaction{Key: k}
	}
	signer := open(*allowedProfile)
	included(t, sender, signer)
	reader := open(*deniedProfile)
	chain := big.NewInt(1337)
	tx := types.NewTx(&types.DynamicFeeTx{ChainID: chain, To: &sender, Gas: 21000, GasFeeCap: big.NewInt(1), GasTipCap: big.NewInt(1)})
	_, err = reader.SignTx(t.Context(), tx, types.LatestSignerForChainID(chain))
	var denied smithy.APIError
	if !errors.As(err, &denied) || denied.ErrorCode() != "AccessDeniedException" {
		t.Fatalf("expected KMS Sign access denied, got %v", err)
	}
}

// Exercise the IAM gate's named profile using environment credentials as the source for AssumeRole.
func TestKMSRoleProfile(t *testing.T) {
	const roleARN = "arn:aws:iam::123456789012:role/operator"
	cfgFile := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(cfgFile, []byte("[profile operator]\nrole_arn="+roleARN+"\ncredential_source=Environment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", cfgFile)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", os.DevNull)
	t.Setenv("AWS_ACCESS_KEY_ID", "source-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "source-secret")
	t.Setenv("AWS_SESSION_TOKEN", "source-token")
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "false")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Target") == "TrentService.GetPublicKey" {
			if !strings.Contains(r.Header.Get("Authorization"), "Credential=role-key/") || r.Header.Get("X-Amz-Security-Token") != "role-token" {
				t.Error("KMS did not use the assumed role")
			}
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"__type":"AccessDeniedException","message":"test role denied GetPublicKey"}`)
			return
		}
		if r.FormValue("Action") != "AssumeRole" || r.FormValue("RoleArn") != roleARN || !strings.Contains(r.Header.Get("Authorization"), "Credential=source-key/") || r.Header.Get("X-Amz-Security-Token") != "source-token" {
			t.Error("unexpected STS role or source identity")
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, `<AssumeRoleResponse><AssumeRoleResult><Credentials><AccessKeyId>role-key</AccessKeyId><SecretAccessKey>role-secret</SecretAccessKey><SessionToken>role-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`)
	}))
	defer server.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", server.URL)
	t.Setenv("AWS_ENDPOINT_URL_KMS", server.URL)
	_, err := openProfileKey(t.Context(), "operator", "arn:aws:kms:eu-west-1:123456789012:key/fixture", common.Address{})
	var denied smithy.APIError
	if !errors.As(err, &denied) || denied.ErrorCode() != "AccessDeniedException" {
		t.Fatalf("expected fixture KMS denial: %v", err)
	}
}

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/metisl2/metis/executor/scheduler"
)

func TestAWSDefaultCredentials(t *testing.T) {
	for _, source := range []string{"environment", "profile"} {
		t.Run(source, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_WEB_IDENTITY_TOKEN_FILE"} {
				t.Setenv(name, "")
			}
			t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
			file := filepath.Join(dir, "credentials")
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", file)
			t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
			t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "false")
			const access = "fixture-access"
			const token = "fixture-session"
			if source == "environment" {
				t.Setenv("AWS_ACCESS_KEY_ID", access)
				t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
				t.Setenv("AWS_SESSION_TOKEN", token)
			} else {
				if err := os.WriteFile(file, []byte("[operator]\naws_access_key_id="+access+"\naws_secret_access_key=fixture-secret\naws_session_token="+token+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("AWS_PROFILE", "operator")
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				service := "s3"
				region := "eu-west-1"
				if r.Header.Get("X-Amz-Target") == "TrentService.GetPublicKey" {
					service, region = "kms", "ap-south-1"
				}
				auth := r.Header.Get("Authorization")
				if !strings.Contains(auth, "Credential="+access+"/") || !strings.Contains(auth, "/"+region+"/"+service+"/aws4_request") || r.Header.Get("X-Amz-Security-Token") != token {
					t.Errorf("%s request used unexpected credentials or region", service)
				}
				if service == "kms" {
					w.Header().Set("Content-Type", "application/x-amz-json-1.1")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"__type":"AccessDeniedException","message":"fixture denial"}`))
				}
			}))
			defer server.Close()
			t.Setenv("AWS_ENDPOINT_URL_KMS", server.URL)
			t.Setenv("AWS_REGION", "us-east-1")
			key := workingKey{cfg: scheduler.Configuration{KMSKeyARN: "arn:aws:kms:ap-south-1:123456789012:key/fixture"}}
			_, err := key.SignTx(t.Context(), types.NewTx(&types.LegacyTx{}), types.HomesteadSigner{})
			if err == nil || !strings.Contains(err.Error(), "fixture denial") {
				t.Fatalf("KMS request: %v", err)
			}
			r := replicas{Region: "eu-west-1", Endpoints: [2]string{server.URL, server.URL}, Buckets: [2]string{"primary", "mirror"}}
			stores, db, err := r.open(t.Context(), filepath.Join(dir, "index"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			for _, store := range stores {
				if _, err := store.Client.HeadBucket(t.Context(), &s3.HeadBucketInput{Bucket: aws.String(store.Bucket)}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

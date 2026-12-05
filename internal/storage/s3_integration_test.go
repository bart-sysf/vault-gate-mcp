package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
)

// integrationStorage returns the storage configuration of the S3-compatible
// server named by VAULT_GATE_TEST_S3_* and a fresh random key prefix. It
// skips the test when VAULT_GATE_TEST_S3_ENDPOINT is unset.
func integrationStorage(t *testing.T) (config.Storage, string) {
	t.Helper()
	endpoint := os.Getenv("VAULT_GATE_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("VAULT_GATE_TEST_S3_ENDPOINT is not set")
	}
	yml := fmt.Sprintf(`
storage:
  endpoint: %q
  region: %q
  bucket: %q
  path_style: true
  access_key_env: VAULT_GATE_TEST_S3_ACCESS_KEY
  secret_key_env: VAULT_GATE_TEST_S3_SECRET_KEY
clients:
  - name: agent
    token_env: TOKEN
`, endpoint, os.Getenv("VAULT_GATE_TEST_S3_REGION"), os.Getenv("VAULT_GATE_TEST_S3_BUCKET"))
	cfg, err := config.Parse([]byte(yml), func(k string) (string, bool) {
		if k == "TOKEN" {
			return strings.Repeat("t", 32), true
		}
		return os.LookupEnv(k)
	})
	if err != nil {
		t.Fatalf("integration config: %v", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	return cfg.Storage, "it-" + hex.EncodeToString(b[:]) + "/"
}

func errorCode(err error) string {
	var re *awshttp.ResponseError
	if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusPreconditionFailed {
		return "412"
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return err.Error()
}

func TestIntegrationS3Contract(t *testing.T) {
	cfg, prefix := integrationStorage(t)
	ctx := context.Background()
	s, err := NewS3(cfg, WithPageSize(2))
	if err != nil {
		t.Fatal(err)
	}

	// Put, then read back with GET and HEAD, including user metadata.
	keys := []string{prefix + "a.md", prefix + "b.md", prefix + "c/d.md", prefix + "Café/Ünïcode.md", prefix + "e.md"}
	bodies := map[string][]byte{}
	var firstETag string
	for i, k := range keys {
		data := []byte(fmt.Sprintf("# Note %d\n", i))
		bodies[k] = data
		etag, err := s.Put(ctx, k, data, PutOptions{ContentType: "text/markdown", Metadata: map[string]string{"mtime": "1764842400.123"}})
		if err != nil {
			t.Fatalf("Put %q: %v", k, err)
		}
		if i == 0 {
			firstETag = etag
		}
	}
	data, info, err := s.Get(ctx, keys[0], 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, bodies[keys[0]]) || info.Size != int64(len(data)) || info.ETag == "" {
		t.Errorf("Get = %q, %+v", data, info)
	}
	if info.Metadata["mtime"] != "1764842400.123" {
		t.Errorf("GET metadata = %v, want mtime round-trip", info.Metadata)
	}
	if _, _, err := s.Get(ctx, keys[0], 3); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Get with a small limit: %v, want ErrTooLarge", err)
	}
	head, err := s.Head(ctx, keys[3])
	if err != nil {
		t.Fatal(err)
	}
	if head.Size != int64(len(bodies[keys[3]])) || head.Metadata["mtime"] != "1764842400.123" || head.ContentType != "text/markdown" {
		t.Errorf("Head = %+v", head)
	}
	t.Logf("metadata-roundtrip: %t", info.Metadata["mtime"] == "1764842400.123" && head.Metadata["mtime"] == "1764842400.123")
	if _, err := s.Head(ctx, prefix+"missing.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Head missing: %v, want ErrNotFound", err)
	}
	if _, _, err := s.Get(ctx, prefix+"missing.md", 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get missing: %v, want ErrNotFound", err)
	}

	// Listing with page size 2 over 5 keys delivers every key once.
	var listed []string
	if err := s.List(ctx, prefix, func(o Object) error { listed = append(listed, o.Key); return nil }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(listed)
	want := slices.Clone(keys)
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Errorf("listed = %q, want %q", listed, want)
	}

	// Observations for the compatibility notes; they never fail the test.
	sum := md5.Sum(bodies[keys[0]])
	t.Logf("etag-md5: %t", firstETag == `"`+hex.EncodeToString(sum[:])+`"`)

	supported, err := NewS3(cfg, WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenSupported))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supported.Put(ctx, prefix+"checksum.md", []byte("checksum test\n"), PutOptions{}); err != nil {
		t.Logf("checksum-when-supported: %s", errorCode(err))
	} else {
		t.Logf("checksum-when-supported: ok")
	}

	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(keys[1]),
		Body:          bytes.NewReader([]byte("replacement\n")),
		ContentLength: aws.Int64(int64(len("replacement\n"))),
		IfNoneMatch:   aws.String("*"),
	})
	switch {
	case err != nil:
		t.Logf("if-none-match: %s", errorCode(err))
	default:
		got, _, gerr := s.Get(ctx, keys[1], 1024)
		if gerr == nil && string(got) == "replacement\n" {
			t.Logf("if-none-match: overwritten")
		} else {
			t.Logf("if-none-match: accepted without overwrite (%v)", gerr)
		}
	}
}

func TestIntegrationProbe(t *testing.T) {
	cfg, prefix := integrationStorage(t)
	ctx := context.Background()
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := prefix + ProbeKeySuffix
	got, err := Probe(ctx, s, key)
	if err != nil {
		t.Fatal(err)
	}
	// The compatibility target ignores write conditions.
	if got != CapNone {
		t.Errorf("Probe = %q, want %q", got, CapNone)
	}
	if _, err := s.Head(ctx, key); err != nil {
		t.Errorf("Head of the marker: %v", err)
	}
}

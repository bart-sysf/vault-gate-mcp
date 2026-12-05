package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
)

const testBucket = "test-bucket"

// testStorageConfig parses a minimal configuration pointing at endpoint with
// generated dummy credentials, then applies mutate.
func testStorageConfig(t *testing.T, endpoint string, mutate func(*config.Storage)) config.Storage {
	t.Helper()
	yml := fmt.Sprintf(`
storage:
  endpoint: %q
  region: test-region
  bucket: %s
  path_style: true
  max_retries: 1
  request_timeout: 5s
  access_key_env: ACCESS
  secret_key_env: SECRET
clients:
  - name: agent
    token_env: TOKEN
`, endpoint, testBucket)
	env := map[string]string{"ACCESS": "dummy-access", "SECRET": "dummy-secret-value", "TOKEN": strings.Repeat("t", 32)}
	cfg, err := config.Parse([]byte(yml), func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if mutate != nil {
		mutate(&cfg.Storage)
	}
	return cfg.Storage
}

func newTestS3(t *testing.T, endpoint string, mutate func(*config.Storage), opts ...S3Option) *S3 {
	t.Helper()
	opts = append([]S3Option{WithMaxBackoff(10 * time.Millisecond)}, opts...)
	s, err := NewS3(testStorageConfig(t, endpoint, mutate), opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// recorder is a canned S3 server that records every request it sees.
type recorder struct {
	mu       sync.Mutex
	requests []*http.Request
	headers  []http.Header
	handle   func(w http.ResponseWriter, r *http.Request, n int)
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	rec.mu.Lock()
	rec.requests = append(rec.requests, r)
	rec.headers = append(rec.headers, r.Header.Clone())
	n := len(rec.requests)
	rec.mu.Unlock()
	rec.handle(w, r, n)
}

func (rec *recorder) count() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return len(rec.requests)
}

func listXML(truncated bool, token string, keys ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&b, "<Name>%s</Name><Prefix>vault/</Prefix><KeyCount>%d</KeyCount><MaxKeys>2</MaxKeys><IsTruncated>%t</IsTruncated>", testBucket, len(keys), truncated)
	if token != "" {
		fmt.Fprintf(&b, "<NextContinuationToken>%s</NextContinuationToken>", token)
	}
	for _, k := range keys {
		fmt.Fprintf(&b, `<Contents><Key>%s</Key><LastModified>2026-12-01T10:00:00.000Z</LastModified><ETag>&quot;abc&quot;</ETag><Size>7</Size><StorageClass>STANDARD</StorageClass></Contents>`, k)
	}
	b.WriteString("</ListBucketResult>")
	return b.String()
}

func listPages(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	if r.URL.Query().Get("continuation-token") == "" {
		_, _ = io.WriteString(w, listXML(true, "page2", "vault/a.md", "vault/b.md"))
		return
	}
	_, _ = io.WriteString(w, listXML(false, "", "vault/c.md"))
}

func collect(t *testing.T, s *S3) ([]Object, error) {
	t.Helper()
	var got []Object
	err := s.List(context.Background(), "vault/", func(o Object) error { got = append(got, o); return nil })
	return got, err
}

func TestS3ListTwoPages(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, _ int) { listPages(w, r) }}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	got, err := collect(t, newTestS3(t, srv.URL, nil, WithPageSize(2)))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Key != "vault/a.md" || got[2].Key != "vault/c.md" {
		t.Fatalf("objects = %+v, want a, b, c", got)
	}
	want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if o := got[0]; o.Size != 7 || o.ETag != `"abc"` || !o.LastModified.Equal(want) || o.LastModified.Location() != time.UTC {
		t.Errorf("object = %+v", o)
	}
	for _, r := range rec.requests {
		if r.URL.Path != "/"+testBucket || r.URL.Query().Get("list-type") != "2" || r.URL.Query().Get("max-keys") != "2" || r.URL.Query().Get("prefix") != "vault/" {
			t.Errorf("list request %s %s", r.Method, r.URL)
		}
	}
}

func TestS3ListErrorOnPageTwoAfterRetries(t *testing.T) {
	var page2 int
	var mu sync.Mutex
	rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, _ int) {
		if r.URL.Query().Get("continuation-token") != "" {
			mu.Lock()
			page2++
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>boom</Message></Error>`)
			return
		}
		listPages(w, r)
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	got, err := collect(t, newTestS3(t, srv.URL, nil, WithPageSize(2)))
	if err == nil {
		t.Fatal("List succeeded, want error")
	}
	if len(got) != 2 {
		t.Errorf("delivered %d objects before the error, want 2", len(got))
	}
	if page2 != 2 {
		t.Errorf("page 2 attempts = %d, want 2 (max_retries 1)", page2)
	}
	if strings.Contains(err.Error(), "dummy-secret-value") || strings.Contains(err.Error(), "dummy-access") {
		t.Errorf("error reveals credentials: %v", err)
	}
}

func TestS3NoRetriesMakesOneAttempt(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	s := newTestS3(t, srv.URL, func(c *config.Storage) { c.MaxRetries = 0 })
	if _, err := s.Head(context.Background(), "vault/a.md"); err == nil {
		t.Fatal("Head succeeded, want error")
	}
	if n := rec.count(); n != 1 {
		t.Errorf("attempts = %d, want 1", n)
	}
}

func TestS3RequestTimeout(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, _ int) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	s := newTestS3(t, srv.URL, func(c *config.Storage) {
		c.MaxRetries = 0
		c.RequestTimeoutDuration = time.Second
	})
	start := time.Now()
	if _, err := s.Head(context.Background(), "vault/a.md"); err == nil {
		t.Fatal("Head succeeded, want timeout")
	}
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Errorf("Head took %v, want about 1s", d)
	}
}

func TestS3GetPathStyleMetadataAndLimit(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, _ int) {
		w.Header().Set("X-Amz-Meta-Mtime", "1764842400.123")
		w.Header().Set("ETag", `"abc"`)
		w.Header().Set("Content-Type", "text/markdown")
		w.Header().Set("Last-Modified", "Mon, 01 Dec 2026 10:00:00 GMT")
		_, _ = io.WriteString(w, "# Plan\n")
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := newTestS3(t, srv.URL, nil)

	data, info, err := s.Get(context.Background(), "vault/Projects/Plan.md", 7)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "# Plan\n" || info.Metadata["mtime"] != "1764842400.123" || info.ETag != `"abc"` || info.ContentType != "text/markdown" {
		t.Errorf("data %q info %+v", data, info)
	}
	if p := rec.requests[0].URL.Path; p != "/"+testBucket+"/vault/Projects/Plan.md" {
		t.Errorf("path = %q, want path-style /<bucket>/<key>", p)
	}

	if _, _, err := s.Get(context.Background(), "vault/Projects/Plan.md", 6); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
}

func TestS3NotFound(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, _ int) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := newTestS3(t, srv.URL, nil)

	if _, err := s.Head(context.Background(), "vault/x.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Head err = %v, want ErrNotFound", err)
	}
	if _, _, err := s.Get(context.Background(), "vault/x.md", 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get err = %v, want ErrNotFound", err)
	}
}

func TestS3PutSendsNoChecksums(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("ETag", `"def"`)
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := newTestS3(t, srv.URL, nil)

	etag, err := s.Put(context.Background(), "vault/a.md", []byte("hello"), PutOptions{ContentType: "text/markdown", Metadata: map[string]string{"mtime": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if etag != `"def"` {
		t.Errorf("etag = %q", etag)
	}
	h := rec.headers[0]
	for name := range h {
		l := strings.ToLower(name)
		if strings.HasPrefix(l, "x-amz-checksum-") || l == "x-amz-sdk-checksum-algorithm" || l == "x-amz-trailer" {
			t.Errorf("unexpected header %s", name)
		}
	}
	if strings.Contains(h.Get("Content-Encoding"), "aws-chunked") {
		t.Errorf("Content-Encoding = %q", h.Get("Content-Encoding"))
	}
	if h.Get("X-Amz-Meta-Mtime") != "1" || h.Get("Content-Type") != "text/markdown" {
		t.Errorf("headers = %v", h)
	}
}

func TestS3TLSVerification(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, _ *http.Request, _ int) { w.Header().Set("ETag", `"x"`) }}
	srv := httptest.NewTLSServer(rec)
	defer srv.Close()

	strict := newTestS3(t, srv.URL, func(c *config.Storage) { c.MaxRetries = 0 })
	if _, err := strict.Head(context.Background(), "vault/a.md"); err == nil {
		t.Error("Head with verification succeeded against a self-signed server")
	}
	insecure := newTestS3(t, srv.URL, func(c *config.Storage) { c.TLSInsecureSkipVerify = true })
	if _, err := insecure.Head(context.Background(), "vault/a.md"); err != nil {
		t.Errorf("Head with tls_insecure_skip_verify: %v", err)
	}
}

func TestS3SendsOnlyAllowedOperations(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, _ int) {
		if r.URL.Query().Has("list-type") {
			listPages(w, r)
			return
		}
		w.Header().Set("ETag", `"x"`)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "body")
		}
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := newTestS3(t, srv.URL, nil, WithPageSize(2))
	ctx := context.Background()

	if _, err := collect(t, s); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, "vault/a.md", 100); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Head(ctx, "vault/a.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, "vault/a.md", []byte("x"), PutOptions{}); err != nil {
		t.Fatal(err)
	}
	keyPath := "/" + testBucket + "/vault/a.md"
	for _, r := range rec.requests {
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodGet && q.Get("list-type") == "2" && r.URL.Path == "/"+testBucket:
		case r.Method == http.MethodGet && r.URL.Path == keyPath && !q.Has("list-type"):
		case r.Method == http.MethodHead && r.URL.Path == keyPath:
		case r.Method == http.MethodPut && r.URL.Path == keyPath:
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}
	if n := rec.count(); n != 5 {
		t.Errorf("requests = %d, want 5 (2 list pages, get, head, put)", n)
	}
}

func TestS3ListRejectsBrokenPagination(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter, r *http.Request){
		"truncated without token": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, listXML(true, "", "vault/a.md"))
		},
		"repeated token": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, listXML(true, "same", "vault/a.md"))
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{handle: func(w http.ResponseWriter, r *http.Request, n int) {
				if n > 10 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/xml")
				h(w, r)
			}}
			srv := httptest.NewServer(rec)
			defer srv.Close()
			_, err := collect(t, newTestS3(t, srv.URL, func(c *config.Storage) { c.MaxRetries = 0 }, WithPageSize(2)))
			if err == nil || !strings.Contains(err.Error(), "pagination") {
				t.Fatalf("err = %v, want a pagination error", err)
			}
			if n := rec.count(); n > 2 {
				t.Errorf("requests = %d, want at most 2", n)
			}
		})
	}
}

func TestS3PutSingleAttempt(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>boom</Message></Error>`)
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := newTestS3(t, srv.URL, func(c *config.Storage) { c.MaxRetries = 3 })

	_, err := s.Put(context.Background(), "vault/a.md", []byte("hello"), PutOptions{})
	if err == nil {
		t.Fatal("Put succeeded, want an error")
	}
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusInternalServerError {
		t.Errorf("err = %v, want StatusError{500}", err)
	}
	if n := rec.count(); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestS3PutConditionalHeaders(t *testing.T) {
	rec := &recorder{handle: func(w http.ResponseWriter, _ *http.Request, _ int) { w.Header().Set("ETag", `"e2"`) }}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := newTestS3(t, srv.URL, nil)
	ctx := context.Background()

	for _, opts := range []PutOptions{{IfNoneMatch: true}, {IfMatch: `"e1"`}, {}} {
		if _, err := s.Put(ctx, "vault/a.md", []byte("x"), opts); err != nil {
			t.Fatal(err)
		}
	}
	h := rec.headers
	if got := h[0].Get("If-None-Match"); got != "*" || h[0].Get("If-Match") != "" {
		t.Errorf("first: If-None-Match = %q, If-Match = %q", got, h[0].Get("If-Match"))
	}
	if got := h[1].Get("If-Match"); got != `"e1"` || h[1].Get("If-None-Match") != "" {
		t.Errorf("second: If-Match = %q, If-None-Match = %q", got, h[1].Get("If-None-Match"))
	}
	if h[2].Get("If-Match") != "" || h[2].Get("If-None-Match") != "" {
		t.Errorf("third: unexpected condition headers %v", h[2])
	}
}

func TestS3PutErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		code   string
		check  func(error) bool
	}{
		{http.StatusPreconditionFailed, "PreconditionFailed", func(err error) bool { return errors.Is(err, ErrPreconditionFailed) }},
		{http.StatusConflict, "ConditionalRequestConflict", func(err error) bool { return errors.Is(err, ErrConditionalConflict) }},
		{http.StatusNotFound, "NoSuchBucket", func(err error) bool { return errors.Is(err, ErrNotFound) }},
		{http.StatusForbidden, "AccessDenied", func(err error) bool {
			var se *StatusError
			return errors.As(err, &se) && se.Code == http.StatusForbidden
		}},
		{http.StatusServiceUnavailable, "SlowDown", func(err error) bool {
			var se *StatusError
			return errors.As(err, &se) && se.Code == http.StatusServiceUnavailable
		}},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			rec := &recorder{handle: func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>m</Message></Error>`, tc.code)
			}}
			srv := httptest.NewServer(rec)
			defer srv.Close()
			s := newTestS3(t, srv.URL, func(c *config.Storage) { c.MaxRetries = 3 })
			_, err := s.Put(context.Background(), "vault/a.md", []byte("x"), PutOptions{IfNoneMatch: true})
			if !tc.check(err) {
				t.Errorf("err = %v", err)
			}
			if n := rec.count(); n != 1 {
				t.Errorf("requests = %d, want 1", n)
			}
		})
	}
}

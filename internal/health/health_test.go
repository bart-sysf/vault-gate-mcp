package health

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func notReady() (bool, string) { return false, "initial_sync_pending" }

func TestEndpoints(t *testing.T) {
	srv := httptest.NewServer(Handler(notReady))
	defer srv.Close()
	readySrv := httptest.NewServer(Handler(func() (bool, string) { return true, "" }))
	defer readySrv.Close()

	cases := []struct {
		name, base, method, path string
		status                   int
		body                     string
		allow                    string
	}{
		{"healthz", srv.URL, http.MethodGet, "/healthz", 200, `{"status":"ok"}`, ""},
		{"readyz pending", srv.URL, http.MethodGet, "/readyz", 503, `{"ready":false,"reason":"initial_sync_pending"}`, ""},
		{"readyz ready", readySrv.URL, http.MethodGet, "/readyz", 200, `{"ready":true}`, ""},
		{"healthz head", srv.URL, http.MethodHead, "/healthz", 200, "", ""},
		{"readyz head", srv.URL, http.MethodHead, "/readyz", 503, "", ""},
		{"healthz post", srv.URL, http.MethodPost, "/healthz", 405, "", "GET, HEAD"},
		{"readyz delete", srv.URL, http.MethodDelete, "/readyz", 405, "", "GET, HEAD"},
		{"unknown path", srv.URL, http.MethodGet, "/config", 404, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, err := http.NewRequest(c.method, c.base+c.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != c.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, c.status)
			}
			if c.allow != "" && resp.Header.Get("Allow") != c.allow {
				t.Errorf("Allow = %q, want %q", resp.Header.Get("Allow"), c.allow)
			}
			if c.status == 200 || c.status == 503 {
				if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
					t.Errorf("Content-Type = %q", ct)
				}
			}
			if c.method == http.MethodHead && len(body) != 0 {
				t.Errorf("HEAD returned a body: %q", body)
			}
			if c.body != "" && strings.TrimSpace(string(body)) != c.body {
				t.Errorf("body = %q, want %q", body, c.body)
			}
		})
	}
}

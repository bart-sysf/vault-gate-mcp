package app

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadBodyWithinStalledBody(t *testing.T) {
	var called atomic.Bool
	srv := httptest.NewServer(readBodyWithin(100*time.Millisecond, 1<<20, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
	})))
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "POST /mcp HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\nabc"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no response within 2s: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusRequestTimeout || string(body) != "request body read timed out\n" {
		t.Errorf("response = %d %q, want 408", resp.StatusCode, body)
	}
	if called.Load() {
		t.Error("next was called for a stalled body")
	}
}

func TestReadBodyWithinLongHandler(t *testing.T) {
	const d = 100 * time.Millisecond
	type seen struct {
		body string
		err  error
	}
	got := make(chan seen, 1)
	srv := httptest.NewServer(readBodyWithin(d, 1<<20, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		time.Sleep(3 * d)
		got <- seen{string(data), r.Context().Err()}
	})))
	defer srv.Close()

	resp, err := http.Post(srv.URL, "text/plain", strings.NewReader("hello body"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	s := <-got
	if s.body != "hello body" || s.err != nil {
		t.Errorf("next saw body %q, context error %v", s.body, s.err)
	}
}

func TestReadBodyWithinOversize(t *testing.T) {
	const max = 100
	got := make(chan []byte, 1)
	srv := httptest.NewServer(readBodyWithin(time.Second, max, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		got <- data
	})))
	defer srv.Close()

	resp, err := http.Post(srv.URL, "text/plain", bytes.NewReader(bytes.Repeat([]byte("x"), max+10)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if data := <-got; len(data) != max {
		t.Errorf("next saw %d bytes, want %d", len(data), max)
	}
}

func TestHTTPServerLimits(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler(), discardLogger())
	if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 120*time.Second || srv.MaxHeaderBytes != 65536 ||
		srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Errorf("server limits: ReadHeaderTimeout %v, IdleTimeout %v, MaxHeaderBytes %d, ReadTimeout %v, WriteTimeout %v",
			srv.ReadHeaderTimeout, srv.IdleTimeout, srv.MaxHeaderBytes, srv.ReadTimeout, srv.WriteTimeout)
	}
}

// TestUnauthenticatedBodyNotRead checks that /mcp rejects a request without a
// token from its headers alone, without waiting for or buffering its body.
func TestUnauthenticatedBodyNotRead(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	srv := httptest.NewServer(a.handler)
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "POST /mcp HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no response within 2s: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

// TestRejectedRequestReleasesConnection checks that a rejected /mcp request
// whose body stalls gets its answer at once and that the server closes the
// connection within the body deadline instead of waiting for the body.
func TestRejectedRequestReleasesConnection(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	a.bodyTimeout = 200 * time.Millisecond
	srv := httptest.NewServer(a.buildHandler())
	defer srv.Close()

	for name, tc := range map[string]struct {
		header string
		want   int
	}{
		"no token":       {"", http.StatusUnauthorized},
		"wrong token":    {"Authorization: Bearer " + strings.Repeat("x", 40) + "\r\n", http.StatusUnauthorized},
		"foreign origin": {"Origin: https://evil.example\r\nAuthorization: Bearer " + tokenB + "\r\n", http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := io.WriteString(conn, "POST /mcp HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\n"+
				tc.header+"Content-Length: 1000\r\n\r\n{"); err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			br := bufio.NewReader(conn)
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				t.Fatalf("no response within 1s: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.want)
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := br.ReadByte(); err != io.EOF {
				t.Errorf("connection not closed by the server within 2s: %v", err)
			}
		})
	}
}

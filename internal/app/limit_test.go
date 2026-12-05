package app

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// holdHandler signals started for every request and blocks it until release
// is closed.
func holdHandler() (h http.Handler, started chan string, release chan struct{}) {
	started = make(chan string, 64)
	release = make(chan struct{})
	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- r.Header.Get("X-Client")
		<-release
	})
	return h, started, release
}

// waitStarted waits until the next held request reaches the handler, and
// fails the test when none does within 5s.
func waitStarted(t *testing.T, started <-chan string) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach the handler within 5s")
	}
}

// within runs fn and fails the test when it does not return within 5s.
func within(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not return within 5s")
	}
}

func TestLimitPerClient(t *testing.T) {
	next, started, release := holdHandler()
	logs := &syncedBuffer{}
	h := limitPerClient(2, func(r *http.Request) string { return r.Header.Get("X-Client") },
		slog.New(slog.NewJSONHandler(logs, nil)), next)
	do := func(client string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("X-Client", client)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	var held sync.WaitGroup
	codes := make(chan int, 8)
	hold := func(client string) {
		held.Go(func() { codes <- do(client).Code })
		waitStarted(t, started)
	}

	hold("a")
	hold("a")
	var rec *httptest.ResponseRecorder
	within(t, func() { rec = do("a") })
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" || rec.Header().Get("Connection") != "close" ||
		rec.Body.String() != "too many concurrent requests\n" {
		t.Errorf("third request for a = %d %q Retry-After %q", rec.Code, rec.Body, rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(logs.String(), `"msg":"request limit reached","client":"a"`) {
		t.Errorf("logs = %s", logs)
	}
	hold("b")

	close(release)
	released = true
	held.Wait()
	close(codes)
	for c := range codes {
		if c != http.StatusOK {
			t.Errorf("held request = %d, want 200", c)
		}
	}
	if c := do("a").Code; c != http.StatusOK {
		t.Errorf("request for a after release = %d, want 200", c)
	}
}

func TestLimitSkipsUnauthenticated(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	next, started, release := holdHandler()
	srv := httptest.NewServer(a.bearerChain(next))
	defer srv.Close()
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()

	hc := &http.Client{Timeout: 5 * time.Second}
	send := func(token string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Error(err)
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	var held sync.WaitGroup
	codes := make(chan int, 16)
	for range maxConcurrentPerClient {
		held.Go(func() { codes <- send(tokenB) })
	}
	for range maxConcurrentPerClient {
		waitStarted(t, started)
	}

	for round := 0; round < 2; round++ {
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				if c := send(""); c != http.StatusUnauthorized {
					t.Errorf("unauthenticated request = %d, want 401", c)
				}
			})
		}
		wg.Wait()
	}

	if c := send(tokenB); c != http.StatusTooManyRequests {
		t.Errorf("ninth tokenB request = %d, want 429", c)
	}
	held.Go(func() { codes <- send(tokenA) })
	waitStarted(t, started)

	close(release)
	released = true
	held.Wait()
	close(codes)
	n := 0
	for c := range codes {
		n++
		if c != http.StatusOK {
			t.Errorf("held request = %d, want 200", c)
		}
	}
	if n != maxConcurrentPerClient+1 {
		t.Errorf("%d held requests returned, want %d", n, maxConcurrentPerClient+1)
	}
}

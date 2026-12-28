package app

import (
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// maxConcurrentPerClient bounds the in-flight /mcp requests of one client.
const maxConcurrentPerClient = 8

// maxRequestsPerMinute bounds the /mcp requests of one client per minute.
const maxRequestsPerMinute = 300

// ratePerClient lets at most n requests per client through in each fixed
// window of one minute. clientOf names the request's client; "" passes without
// counting. Extra requests get 429 and close the connection.
func ratePerClient(n int, now func() time.Time, clientOf func(*http.Request) string, log *slog.Logger, next http.Handler) http.Handler {
	type window struct {
		start time.Time
		count int
	}
	var mu sync.Mutex
	windows := map[string]*window{} // client names are a fixed, small set
	count := func(name string) (int, time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		t := now()
		w, ok := windows[name]
		if !ok || t.Sub(w.start) >= time.Minute {
			w = &window{start: t}
			windows[name] = w
		}
		w.count++
		return w.count, time.Minute - t.Sub(w.start)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := clientOf(r)
		if name == "" {
			next.ServeHTTP(w, r)
			return
		}
		used, rest := count(name)
		if used <= n {
			next.ServeHTTP(w, r)
			return
		}
		seconds := max(1, int((rest+time.Second-1)/time.Second))
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		w.Header().Set("Connection", "close")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		if used == n+1 {
			log.Warn("request limit reached", "client", name, "limit", "per_minute")
		}
	})
}

// limitPerClient lets at most n requests per client through at once. clientOf
// names the request's client; "" passes without a limit. Extra requests get 429
// and close the connection, so their unread body is not waited for.
func limitPerClient(n int, clientOf func(*http.Request) string, log *slog.Logger, next http.Handler) http.Handler {
	var mu sync.Mutex
	slots := map[string]chan struct{}{} // client names are a fixed, small set
	slotsOf := func(name string) chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		ch, ok := slots[name]
		if !ok {
			ch = make(chan struct{}, n)
			slots[name] = ch
		}
		return ch
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := clientOf(r)
		if name == "" {
			next.ServeHTTP(w, r)
			return
		}
		ch := slotsOf(name)
		select {
		case ch <- struct{}{}:
			defer func() { <-ch }()
			next.ServeHTTP(w, r)
		default:
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Connection", "close")
			http.Error(w, "too many concurrent requests", http.StatusTooManyRequests)
			log.Warn("request limit reached", "client", name)
		}
	})
}

// clientName returns the authenticated client of r, or "".
func clientName(r *http.Request) string {
	if info := auth.TokenInfoFromContext(r.Context()); info != nil {
		return info.UserID
	}
	return ""
}

// bearerChain wraps next in the bearer-token check, the per-client limit per
// minute, the per-client concurrency limit and the bounded body read, in that
// order. The token check uses the headers only, so an unauthenticated request
// is answered before its body is read and never takes a slot; a body is
// buffered only for a client holding a slot.
func (a *App) bearerChain(next http.Handler) http.Handler {
	bearer := auth.RequireBearerToken(a.verifyToken, &auth.RequireBearerTokenOptions{})
	return challenge(bearer(ratePerClient(maxRequestsPerMinute, time.Now, clientName, a.log,
		limitPerClient(maxConcurrentPerClient, clientName, a.log,
			readBodyWithin(a.bodyTimeout, maxRequestBodyBytes+1, next)))))
}

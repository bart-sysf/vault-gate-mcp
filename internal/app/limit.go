package app

import (
	"log/slog"
	"net/http"
)

// maxConcurrentPerClient bounds the in-flight /mcp requests of one client.
const maxConcurrentPerClient = 8

// limitPerClient lets at most n requests per client through at once. clientOf
// names the request's client; "" passes without a limit. Extra requests get 429.
func limitPerClient(n int, clientOf func(*http.Request) string, log *slog.Logger, next http.Handler) http.Handler {
	return next // TODO: stub
}

// clientName returns the authenticated client of r, or "".
func clientName(r *http.Request) string { return "" } // TODO: stub

// bearerChain wraps next in the bearer-token check and the per-client limit.
func (a *App) bearerChain(next http.Handler) http.Handler { return next } // TODO: stub

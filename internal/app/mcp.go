package app

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/health"
	"github.com/bart-sysf/vault-gate-mcp/internal/mcpserver"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
)

// maxRequestBodyBytes bounds a /mcp request body.
const maxRequestBodyBytes = 1 << 20

// tokenLifetime is the expiration given to an authenticated request.
const tokenLifetime = time.Hour

// clientToken is the SHA-256 digest of one client's token.
type clientToken struct {
	name   string
	digest [sha256.Size]byte
}

// buildServers reads the instructions file once and builds one MCP server
// per client.
func (a *App) buildServers(version string) error {
	instructions := ""
	if f := a.cfg.Server.InstructionsFile; f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("app: read instructions: %w", err)
		}
		instructions = string(data)
	}
	deps := mcpserver.Deps{
		Index:        a.local.idx,
		Mirror:       a.local.mir,
		Ready:        a.syncer.Ready,
		Now:          time.Now,
		PollInterval: a.cfg.Mirror.PollIntervalDuration,
		Log:          a.log,
		Writer:       a.writer,
	}
	a.servers = make(map[string]*mcp.Server, len(a.cfg.Clients))
	a.tokens = make([]clientToken, 0, len(a.cfg.Clients))
	for _, c := range a.cfg.Clients {
		a.servers[c.Name] = mcpserver.New(policy.New(c), instructions, version, deps)
		a.tokens = append(a.tokens, clientToken{name: c.Name, digest: sha256.Sum256([]byte(c.Token.Value()))})
	}
	return nil
}

// buildHandler mounts the health endpoints and, with streamable-http, /mcp.
func (a *App) buildHandler() http.Handler {
	mux := http.NewServeMux()
	h := health.Handler(a.ready)
	mux.Handle("/healthz", h)
	mux.Handle("/readyz", h)
	if a.cfg.Server.Transport == "streamable-http" {
		mcpHandler := mcp.NewStreamableHTTPHandler(a.serverFor, &mcp.StreamableHTTPOptions{
			Stateless:           true,
			MaxRequestBodyBytes: maxRequestBodyBytes,
			Logger:              a.log,
		})
		mux.Handle("/mcp", bodyDeadline(a.bodyTimeout, originCheck(a.cfg.Server.AllowedOrigins, a.bearerChain(mcpHandler))))
	}
	return mux
}

// verifyToken authenticates a bearer token by comparing its digest with every
// client's digest in constant time, without stopping at the first match. The
// client identity comes only from the token.
func (a *App) verifyToken(_ context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
	digest := sha256.Sum256([]byte(token))
	match := ""
	for _, t := range a.tokens {
		if subtle.ConstantTimeCompare(digest[:], t.digest[:]) == 1 {
			match = t.name
		}
	}
	if match == "" {
		a.log.Warn("authentication failed", "remote_addr", clientIP(r, a.cfg.Server.TrustedProxyPrefixes).String())
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{UserID: match, Expiration: time.Now().Add(tokenLifetime)}, nil
}

// serverFor returns the authenticated client's MCP server.
func (a *App) serverFor(r *http.Request) *mcp.Server {
	info := auth.TokenInfoFromContext(r.Context())
	if info == nil {
		return nil
	}
	return a.servers[info.UserID]
}

// originCheck rejects a request whose Origin header is present and not
// exactly one of allowed. Requests without Origin pass.
func originCheck(allowed []string, next http.Handler) http.Handler {
	set := make(map[string]bool, len(allowed))
	for _, o := range allowed {
		set[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !set[origin] {
			w.Header().Set("Connection", "close") // don't wait for the unread body
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// challenge makes every 401 carry a WWW-Authenticate header. The SDK
// middleware adds one only for a rejected token, not for a missing or
// non-bearer Authorization header. A 401 also closes the connection, so
// net/http doesn't wait for the unread body of an unauthenticated request
// before answering.
func challenge(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&challengeWriter{ResponseWriter: w}, r)
	})
}

type challengeWriter struct {
	http.ResponseWriter
}

func (w *challengeWriter) WriteHeader(code int) {
	if code == http.StatusUnauthorized {
		if w.Header().Get("WWW-Authenticate") == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		w.Header().Set("Connection", "close")
	}
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer, which the
// streaming responses need for flushing.
func (w *challengeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush forwards to the underlying writer when it supports flushing.
func (w *challengeWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// runStdio serves the stdio client's MCP server until the session ends or ctx
// is cancelled.
func (a *App) runStdio(ctx context.Context) {
	var t mcp.Transport = &mcp.StdioTransport{}
	if a.stdin != nil {
		t = &mcp.IOTransport{Reader: a.stdin, Writer: a.stdout}
	}
	err := a.servers[a.cfg.Server.StdioClient].Run(ctx, t)
	a.log.Info("stdio session ended", slog.Any("error", err))
}

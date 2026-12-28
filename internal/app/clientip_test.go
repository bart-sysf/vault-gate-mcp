package app

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::2/128")}
	for _, tc := range []struct {
		remote string
		header []string
		want   string
	}{
		{"203.0.113.9:1234", []string{"198.51.100.1"}, "203.0.113.9"},
		{"10.0.0.2:80", nil, "10.0.0.2"},
		{"10.0.0.2:80", []string{"198.51.100.7, 198.51.100.1, 10.0.0.5"}, "198.51.100.1"},
		{"10.0.0.2:80", []string{"198.51.100.7", "198.51.100.1", "10.0.0.5"}, "198.51.100.1"},
		{"10.0.0.2:80", []string{"10.0.0.7, 10.0.0.5"}, "10.0.0.7"},
		{"10.0.0.2:80", []string{"garbage"}, "10.0.0.2"},
		{"10.0.0.2:80", []string{"garbage, 198.51.100.1"}, "10.0.0.2"},
		{"10.0.0.2:80", []string{"198.51.100.1:443"}, "10.0.0.2"},
		{"[::ffff:10.0.0.2]:80", []string{"198.51.100.1"}, "198.51.100.1"},
		{"[fd00::2%eth0]:80", []string{"198.51.100.1"}, "198.51.100.1"},
		{"unknown", []string{"198.51.100.1"}, "invalid IP"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.RemoteAddr = tc.remote
		for _, h := range tc.header {
			req.Header.Add("X-Forwarded-For", h)
		}
		if got := clientIP(req, trusted).String(); got != tc.want {
			t.Errorf("%s %q = %s, want %s", tc.remote, tc.header, got, tc.want)
		}
	}
}

func TestMCPLogsClientAddress(t *testing.T) {
	for server, want := range map[string]string{
		"":                                    `"remote_addr":"192.0.2.1"`,
		`, trusted_proxies: ["192.0.2.0/24"]`: `"remote_addr":"198.51.100.1"`,
	} {
		a, logs := syncedApp(t, mcpConfig(t, server))
		post(t, a.handler, map[string]string{"Authorization": "Bearer wrong-token-value-1234567890",
			"X-Forwarded-For": "198.51.100.1"}, initializeBody)
		if !strings.Contains(logs.String(), want) {
			t.Errorf("%q: logs lack %s: %s", server, want, logs)
		}
	}
}

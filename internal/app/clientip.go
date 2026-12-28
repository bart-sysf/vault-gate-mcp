package app

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// clientIP returns the address of the client of r, for the log. It is the
// address of the connection, unless that is a trusted proxy that sends
// X-Forwarded-For: then the last address in it that isn't a trusted proxy, or
// the first one when all are. A header with an entry that isn't an address is
// ignored. An unreadable address of the connection gives the zero Addr.
func clientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	conn, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	remote := conn.Addr().Unmap()
	isTrusted := func(a netip.Addr) bool {
		a = a.WithZone("") // a prefix has no zone and contains no zoned address
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	lines := r.Header.Values("X-Forwarded-For")
	if len(lines) == 0 || !isTrusted(remote) {
		return remote
	}
	var chain []netip.Addr
	for _, entry := range strings.Split(strings.Join(lines, ","), ",") {
		a, err := netip.ParseAddr(strings.TrimSpace(entry))
		if err != nil {
			return remote
		}
		chain = append(chain, a.Unmap())
	}
	for _, a := range slices.Backward(chain) {
		if !isTrusted(a) {
			return a
		}
	}
	return chain[0]
}

// Package httpx holds the HTTP plumbing shared by llbox's listeners: client
// identity behind proxies, request history capture, security headers, network
// allow-lists, rate limiting and JSON helpers.
package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ClientIP resolves the real client address, honouring forwarding headers
// only when the direct peer is a trusted proxy.
type ClientIP struct {
	trusted []netip.Prefix
}

// NewClientIP creates a resolver. An empty trusted list means forwarding
// headers are never believed.
func NewClientIP(trusted []netip.Prefix) *ClientIP {
	return &ClientIP{trusted: append([]netip.Prefix(nil), trusted...)}
}

func (c *ClientIP) isTrusted(a netip.Addr) bool {
	if c == nil {
		return false
	}
	for _, p := range c.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// normalizeAddr unmaps IPv4-in-IPv6 and drops zones so prefix checks and
// comparisons behave identically for both spellings.
func normalizeAddr(a netip.Addr) netip.Addr {
	return a.Unmap().WithZone("")
}

// peerAddr parses r.RemoteAddr; the zero Addr is returned when it is unparsable.
func peerAddr(r *http.Request) netip.Addr {
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return normalizeAddr(ap.Addr())
	}
	if a, err := netip.ParseAddr(r.RemoteAddr); err == nil {
		return normalizeAddr(a)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if a, err := netip.ParseAddr(host); err == nil {
			return normalizeAddr(a)
		}
	}
	return netip.Addr{}
}

// parseHop parses one X-Forwarded-For element (bare IP, ip:port or [v6]:port).
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return normalizeAddr(a), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return normalizeAddr(ap.Addr()), true
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		if a, err := netip.ParseAddr(s[1 : len(s)-1]); err == nil {
			return normalizeAddr(a), true
		}
	}
	return netip.Addr{}, false
}

// lastListValue returns the right-most non-empty comma element across all
// header values: the one appended by the proxy nearest to us.
func lastListValue(h http.Header, name string) string {
	vals := h.Values(name)
	for i := len(vals) - 1; i >= 0; i-- {
		parts := strings.Split(vals[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			if p := strings.TrimSpace(parts[j]); p != "" {
				return p
			}
		}
	}
	return ""
}

func validHost(h string) bool {
	if h == "" || len(h) > 255 {
		return false
	}
	for i := 0; i < len(h); i++ {
		ch := h[i]
		if ch <= ' ' || ch >= 0x7f || ch == '/' || ch == '\\' || ch == '@' || ch == '?' || ch == '#' {
			return false
		}
	}
	return true
}

// Resolve returns the client IP, scheme and host of r.
//
// If the direct peer is trusted, X-Forwarded-For is walked right to left,
// skipping trusted hops; the first untrusted hop is the client. Anything left
// of it is attacker-controlled and ignored. A malformed entry stops the walk
// (we cannot reason about what is left of it), yielding the nearest valid
// hop seen so far or, if none, the peer. If every hop is trusted the
// left-most one is returned. Scheme and host come from X-Forwarded-Proto/Host
// (right-most value) only for trusted peers.
func (c *ClientIP) Resolve(r *http.Request) (ip netip.Addr, scheme, host string) {
	peer := peerAddr(r)
	scheme = "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host = r.Host
	if !peer.IsValid() || !c.isTrusted(peer) {
		return peer, scheme, host
	}

	if p := strings.ToLower(lastListValue(r.Header, "X-Forwarded-Proto")); p == "http" || p == "https" {
		scheme = p
	}
	if h := lastListValue(r.Header, "X-Forwarded-Host"); validHost(h) {
		host = h
	}

	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	ip = peer
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := parseHop(hops[i])
		if !ok {
			return ip, scheme, host
		}
		ip = a
		if !c.isTrusted(a) {
			return ip, scheme, host
		}
	}
	return ip, scheme, host
}

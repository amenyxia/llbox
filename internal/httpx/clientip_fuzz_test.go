package httpx

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func FuzzClientIPResolve(f *testing.F) {
	f.Add("10.0.0.1:1234", "1.2.3.4", "https", "example.com")
	f.Add("203.0.113.5:1", "1.2.3.4, 10.0.0.2", "http", "evil/host")
	f.Add("[::1]:9", "[2001:db8::1]:80, ::ffff:10.0.0.9, junk", "", "")
	f.Add("garbage", ",,,", "HTTPS", "a b")
	trusted := NewClientIP([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")})
	f.Fuzz(func(t *testing.T, remote, xff, proto, host string) {
		r := httptest.NewRequest("GET", "http://x/", nil)
		r.RemoteAddr = remote
		r.Header["X-Forwarded-For"] = []string{xff}
		r.Header["X-Forwarded-Proto"] = []string{proto}
		r.Header["X-Forwarded-Host"] = []string{host}
		peer := peerAddr(r)
		ip, scheme, h := trusted.Resolve(r)
		if scheme != "http" && scheme != "https" {
			t.Fatalf("scheme %q", scheme)
		}
		if peer.IsValid() && !trusted.isTrusted(peer) {
			// Forwarding headers from an untrusted peer are never believed.
			if ip != peer || scheme != "http" || h != r.Host {
				t.Fatalf("untrusted peer %v steered the result: %v %s %s", peer, ip, scheme, h)
			}
		}
		if ip.IsValid() && (ip.Is4In6() || ip.Zone() != "") {
			t.Fatalf("not normalised: %v", ip)
		}
		if h != r.Host && !validHost(h) {
			t.Fatalf("invalid forwarded host accepted: %q", h)
		}
		// A nil resolver trusts nobody.
		var none *ClientIP
		if nip, _, _ := none.Resolve(r); nip != peer {
			t.Fatalf("nil resolver: %v", nip)
		}
	})
}

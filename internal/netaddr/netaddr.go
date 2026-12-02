// Package netaddr turns what people type ("10.0.0.5", "nas.lan:9000",
// "https://llbox.example.com") into addresses llbox can use, and finds the
// addresses of this computer that other computers could reach it at.
package netaddr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultPort is llbox's usual port.
const DefaultPort = "8470"

// HostOf returns the host part of an IP, host name, host:port or URL.
func HostOf(s string) string {
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			return u.Hostname()
		}
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return strings.Trim(s, "[]")
}

// Normalize turns an IP, host name, host:port or URL into an origin like
// http://host:port. A bare host gets port; a URL is kept as given (so
// https://llbox.example.com works).
func Normalize(s, port string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty address")
	}
	if port == "" {
		port = DefaultPort
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "", fmt.Errorf("address %q: want something like http://10.0.0.5:8470", s)
		}
		return strings.TrimRight(s, "/"), nil
	}
	host, p, err := net.SplitHostPort(s)
	if err != nil {
		host, p = strings.Trim(s, "[]"), port
	}
	if host == "" || strings.ContainsAny(host, "/ ?#@") {
		return "", fmt.Errorf("address %q: want an IP address or host name", s)
	}
	return "http://" + net.JoinHostPort(host, p), nil
}

// ListenFor picks the listen address that makes origin reachable: the IP
// itself when the address is an IP; otherwise "" (a host name or a proxy
// URL is the user's own setup, so the listen address stays as it is).
func ListenFor(origin, port string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		return ""
	}
	if u.Port() != "" {
		port = u.Port()
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// PrivateAddrs lists this computer's home-network and VPN addresses.
func PrivateAddrs() []netip.Addr {
	var out []netip.Addr
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10") // Tailscale and similar
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if ip.Is4() && (ip.IsPrivate() || cgnat.Contains(ip)) {
				out = append(out, ip)
			}
		}
	}
	return out
}

// Suggestion is an address this computer could be reached at.
type Suggestion struct {
	Address string `json:"address"` // origin, e.g. http://192.168.1.20:8470
	Kind    string `json:"kind"`    // "home" (private network) or "vpn"
}

// Suggestions lists the private network and VPN addresses of this computer
// with port (the llbox port).
func Suggestions(port string) []Suggestion {
	if port == "" {
		port = DefaultPort
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	var out []Suggestion
	for _, ip := range PrivateAddrs() {
		kind := "home"
		if cgnat.Contains(ip) {
			kind = "vpn"
		}
		out = append(out, Suggestion{Address: "http://" + net.JoinHostPort(ip.String(), port), Kind: kind})
	}
	return out
}

// Port returns the port of a host:port listen address ("" if none).
func Port(listen string) string {
	_, p, _ := net.SplitHostPort(listen)
	return p
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10") // Tailscale and similar VPNs

// IsPublicIP reports whether ip is reached across the internet: not this
// computer, not a home or office network (10/8, 172.16/12, 192.168/16, IPv6
// fc00::/7), not a VPN range (100.64/10) and not link-local.
func IsPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return true // can't tell: treat as exposed
	}
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || cgnatPrefix.Contains(ip))
}

type hostVerdict struct {
	public  bool
	expires time.Time
}

var hostCache sync.Map // host -> hostVerdict

const hostCacheTTL = 30 * time.Second

// IsPublicHost reports whether a host (an IP or a name) is reached across the
// internet. A name is looked up: it is public when any address it points at is
// public, or when it can't be looked up (so the answer errs on the side of
// treating the path as exposed).
func IsPublicHost(ctx context.Context, host string) bool {
	host = strings.Trim(host, "[]")
	if ip, err := netip.ParseAddr(host); err == nil {
		return IsPublicIP(ip)
	}
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return false
	}
	if v, ok := hostCache.Load(host); ok && time.Now().Before(v.(hostVerdict).expires) {
		return v.(hostVerdict).public
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(lctx, "ip", host)
	public := err != nil || len(ips) == 0
	for _, ip := range ips {
		if IsPublicIP(ip) {
			public = true
		}
	}
	if ctx.Err() == nil {
		hostCache.Store(host, hostVerdict{public, time.Now().Add(hostCacheTTL)})
	}
	return public
}

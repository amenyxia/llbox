package doctor

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
)

// Level classifies a finding.
type Level string

const (
	OK   Level = "ok"
	Info Level = "info"
	Warn Level = "warn"
	Fail Level = "fail"
)

// Finding is one line of a report.
type Finding struct {
	Level   Level  `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Bind describes one port's bind address.
type Bind struct {
	Addr     string `json:"addr"`
	Loopback bool   `json:"loopback"` // reachable only from this machine
}

// ExposureReport summarizes how reachable and how protected the node is.
type ExposureReport struct {
	Llbox    Bind      `json:"llbox"`
	Gateway  Bind      `json:"gateway"`
	Findings []Finding `json:"findings"`
}

// RequestView is what the current request reveals about the path to the
// node (via trusted proxies), if the report is produced for an HTTP request.
type RequestView struct {
	Scheme   string
	ClientIP netip.Addr
}

// Exposure evaluates the config and API keys. view may be nil (CLI).
func Exposure(cfg *config.Config, keys []auth.APIKey, view *RequestView, now time.Time) ExposureReport {
	return ExposureWith(cfg, keys, view, now, nil)
}

// ExposureWith is Exposure plus the names of the linked computers this
// computer talks to without encryption across the internet (a link set to
// "off" whose address is public), which only the running node knows.
func ExposureWith(cfg *config.Config, keys []auth.APIKey, view *RequestView, now time.Time, plainLinks []string) ExposureReport {
	r := ExposureReport{Llbox: bindOf(cfg.Listen.Llbox), Gateway: bindOf(cfg.Listen.Gateway)}
	add := func(l Level, code, msg string) { r.Findings = append(r.Findings, Finding{l, code, msg}) }

	if r.Llbox.Loopback && r.Gateway.Loopback {
		add(OK, "loopback_only", "Both ports listen on loopback only; nothing is reachable from the network.")
	}
	uiHidden := cfg.UI.Mode == config.UIOff || cfg.UI.Mode == config.UILocal
	if !r.Llbox.Loopback && uiHidden {
		if cfg.UI.Mode == config.UIOff {
			add(OK, "ui_off", "The web interface is turned off: the sign-in page isn't reachable from the network. Only linking with other computers is served on the llbox port.")
		} else {
			add(OK, "ui_local", "The web interface only answers requests made from this machine; the sign-in page isn't reachable from the network.")
		}
	} else if !r.Llbox.Loopback {
		if len(cfg.Network.AdminAllow) == 0 {
			add(Warn, "admin_open", fmt.Sprintf("The llbox port (%s) accepts admin/UI connections from any address. Consider network.admin_allow (e.g. your LAN/VPN ranges).", cfg.Listen.Llbox))
		} else {
			add(OK, "admin_allowlist", "Admin/UI access is limited to network.admin_allow.")
		}
	}
	if !r.Gateway.Loopback {
		add(Info, "gateway_exposed", fmt.Sprintf("The gateway port (%s) is reachable from the network; every request still needs an API key or sign-in.", cfg.Listen.Gateway))
	}
	if !r.Llbox.Loopback || !r.Gateway.Loopback {
		add(Info, "https_proxy", "llbox speaks plain HTTP. Expose it publicly only through an HTTPS reverse proxy listed in network.trusted_proxies.")
		if onlyLoopbackTrusted(cfg.Network.TrustedPrefixes()) {
			add(Info, "proxy_not_trusted", "Only loopback proxies are trusted. If your reverse proxy runs on another host or in a container (e.g. a Docker bridge address), add it to network.trusted_proxies — otherwise every client appears to be the proxy and shares one rate limit and lockout.")
		}
	}

	for _, p := range cfg.Network.TrustedPrefixes() {
		if p.Bits() == 0 {
			add(Fail, "trust_everyone", fmt.Sprintf("network.trusted_proxies contains %s: any client can spoof its IP and scheme via X-Forwarded-* headers.", p))
		}
	}

	// Mesh traffic between computers is encrypted by llbox itself whenever
	// it crosses the internet; what is left to report is what switches that
	// off.
	for _, addr := range cfg.MeshAddresses() {
		u, err := url.Parse(addr)
		if err != nil || u.Scheme != "http" || u.Host == "" {
			continue
		}
		host := u.Hostname()
		public := false
		if ip, err := netip.ParseAddr(host); err == nil {
			public = !isPrivate(ip)
		} else {
			public = !privateName(host)
		}
		if public && cfg.Mesh.Encryption != config.EncryptionOptional {
			add(OK, "mesh_encrypted", fmt.Sprintf("Other computers reach this one over the internet at %s. llbox encrypts that connection itself (no certificate needed), and refuses unencrypted requests from the internet.", u.Host))
		}
	}
	if cfg.Mesh.Encryption == config.EncryptionOptional {
		add(Warn, "mesh_encryption_optional", "This computer accepts unencrypted connections from the internet (mesh.encryption: optional). Anyone between your computers can read prompts and replies. Set it back to required with `llbox link encryption --this-computer required`.")
	}
	for _, name := range plainLinks {
		add(Warn, "mesh_link_unencrypted", fmt.Sprintf("The link to %s is set to not be encrypted and crosses the internet: anyone between these computers can read prompts and replies. Turn it back on with `llbox link encryption %s auto`.", name, name))
	}

	if view != nil && view.Scheme != "https" && view.ClientIP.IsValid() && !isPrivate(view.ClientIP) {
		add(Warn, "plain_http_public", "This page was loaded over plain HTTP from a public address: passwords and session cookies cross the network unencrypted.")
	}

	var noExpiry, adminKeys int
	var noExpiryNames []string
	for _, k := range keys {
		if k.RevokedAt != nil || (k.ExpiresAt != nil && k.ExpiresAt.Before(now)) {
			continue
		}
		if k.ExpiresAt == nil {
			noExpiry++
			noExpiryNames = append(noExpiryNames, strconv.Quote(k.Name))
		}
		if len(k.Grants.Capabilities) > 0 && len(k.AllowCIDRs) == 0 {
			adminKeys++
		}
	}
	if noExpiry > 0 {
		msg := fmt.Sprintf("%d API keys never expire: %s. Consider giving them an expiry date.", noExpiry, strings.Join(noExpiryNames, ", "))
		if noExpiry == 1 {
			msg = fmt.Sprintf("The API key %s never expires. Consider giving it an expiry date.", noExpiryNames[0])
		}
		add(Warn, "keys_no_expiry", msg)
	}
	if adminKeys > 0 {
		msg := fmt.Sprintf("%d API keys with management permissions work from any address. Limiting them to known addresses is safer.", adminKeys)
		if adminKeys == 1 {
			msg = "1 API key with management permissions works from any address. Limiting it to known addresses is safer."
		}
		add(Info, "keys_mgmt_unrestricted", msg)
	}
	if cfg.Network.BaseDomain != "" {
		add(Info, "subdomains", fmt.Sprintf("Subdomain mounts need wildcard DNS (*.%s) pointing at your reverse proxy, which must preserve the Host header.", cfg.Network.BaseDomain))
	}
	return r
}

func onlyLoopbackTrusted(ps []netip.Prefix) bool {
	for _, p := range ps {
		if !p.Addr().IsLoopback() {
			return false
		}
	}
	return true
}

func bindOf(addr string) Bind {
	host, _, err := net.SplitHostPort(addr)
	b := Bind{Addr: addr}
	if err != nil {
		return b
	}
	if host == "localhost" {
		b.Loopback = true
		return b
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		b.Loopback = ip.IsLoopback()
	}
	return b
}

func isPrivate(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		// CGNAT range, used by Tailscale and similar VPNs.
		netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

// privateName reports host names that only resolve on a local network.
func privateName(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "localhost" || !strings.Contains(h, ".") {
		return true
	}
	for _, suf := range []string{".local", ".lan", ".home", ".internal", ".home.arpa", ".ts.net"} {
		if strings.HasSuffix(h, suf) {
			return true
		}
	}
	return false
}

// Package config loads and validates config.yaml — the small, human-edited
// part of a node's configuration (identity, ports, network trust). Everything
// else lives in the database.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Default ports. llbox always uses its own ports, never 80/443.
const (
	DefaultLlboxAddr   = "127.0.0.1:8470"
	DefaultGatewayAddr = "127.0.0.1:8471"
)

// Config is the parsed config.yaml.
type Config struct {
	Node    Node    `yaml:"node"`
	Listen  Listen  `yaml:"listen"`
	Network Network `yaml:"network"`
	Session Session `yaml:"sessions"`
	History History `yaml:"history"`
	Models  Models  `yaml:"models"`
	Mesh    Mesh    `yaml:"mesh"`
	UI      UI      `yaml:"ui"`
}

// Web interface modes (ui.mode).
const (
	UIOn    = "on"    // the web UI and management API answer anyone who can reach the port
	UILocal = "local" // only requests made from this machine (no proxy in between)
	UIOff   = "off"   // no web UI or management API over the network at all
)

// UI controls who can reach the web interface on the llbox port. The mesh
// endpoints, /health and share links are always served.
type UI struct {
	Mode string `yaml:"mode"`
}

// ValidUIMode reports whether m is one of on, local, off.
func ValidUIMode(m string) bool { return m == UIOn || m == UILocal || m == UIOff }

// Mesh configures linking this node with the owner's other nodes.
type Mesh struct {
	// URL is how the other nodes reach this node's llbox port (e.g.
	// http://10.0.0.5:8470 over a VPN). Empty means network.public_url.
	// Mesh traffic is signed; use HTTPS or a private network for privacy.
	URL string `yaml:"url"`
}

// Models configures where model files live.
type Models struct {
	// Dir is the models folder: downloads land here and the file manager is
	// confined to it. Empty means "models" inside the data directory; a
	// relative path is resolved against the data directory.
	Dir string `yaml:"dir"`
}

// Node identifies this machine.
type Node struct {
	// Name is the node's display name and mesh identifier. Defaults to the
	// hostname.
	Name string `yaml:"name"`
}

// Listen holds the two ports.
type Listen struct {
	// Llbox serves the admin UI, management API, MCP and /mesh/.
	Llbox string `yaml:"llbox"`
	// Gateway serves model routes and mounts.
	Gateway string `yaml:"gateway"`
}

// Network holds the trust settings for requests arriving from the network.
type Network struct {
	// TrustedProxies are the CIDRs whose X-Forwarded-* headers are honored.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// AdminAllow limits who can reach the UI and management API on the
	// llbox port. Empty means no restriction. /mesh/ is not affected.
	AdminAllow []string `yaml:"admin_allow"`
	// BaseDomain enables subdomain mounts (<mount>.<base_domain>).
	BaseDomain string `yaml:"base_domain"`
	// PublicURL is the externally reachable origin of this node's llbox
	// port (e.g. https://llbox.example.com). Share links are built from it;
	// when empty they use the origin of the request that created them.
	PublicURL string `yaml:"public_url"`

	trusted []netip.Prefix
	allow   []netip.Prefix
}

// Session configures login sessions.
type Session struct {
	IdleTimeout Duration `yaml:"idle_timeout"`
	Lifetime    Duration `yaml:"lifetime"`
}

// History configures the request history retention.
type History struct {
	MaxEntries int      `yaml:"max_entries"`
	MaxAge     Duration `yaml:"max_age"`
}

// Duration is a time.Duration that (un)marshals as a Go duration string.
type Duration struct{ time.Duration }

// UnmarshalYAML parses "90m", "720h", etc.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: invalid duration %q", n.Line, s)
	}
	d.Duration = v
	return nil
}

// MarshalYAML renders the duration as a string.
func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// Default returns a config with every default filled in.
func Default() *Config {
	c := &Config{}
	c.applyDefaults()
	return c
}

func (c *Config) applyDefaults() {
	if c.Node.Name == "" {
		h, _ := os.Hostname()
		c.Node.Name = sanitizeName(h)
		if c.Node.Name == "" {
			// Empty or unusable hostname (e.g. some containers).
			c.Node.Name = "llbox"
		}
	}
	if c.Listen.Llbox == "" {
		c.Listen.Llbox = DefaultLlboxAddr
	}
	if c.Listen.Gateway == "" {
		c.Listen.Gateway = DefaultGatewayAddr
	}
	if c.Network.TrustedProxies == nil {
		c.Network.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	}
	if c.UI.Mode == "" {
		c.UI.Mode = UIOn
	}
	if c.Session.IdleTimeout.Duration == 0 {
		c.Session.IdleTimeout.Duration = 7 * 24 * time.Hour
	}
	if c.Session.Lifetime.Duration == 0 {
		c.Session.Lifetime.Duration = 30 * 24 * time.Hour
	}
	if c.History.MaxEntries == 0 {
		c.History.MaxEntries = 50_000
	}
	if c.History.MaxAge.Duration == 0 {
		c.History.MaxAge.Duration = 30 * 24 * time.Hour
	}
}

// Validate checks the config and pre-parses network prefixes.
func (c *Config) Validate() error {
	var errs []error
	if c.Node.Name == "" || c.Node.Name != sanitizeName(c.Node.Name) {
		errs = append(errs, fmt.Errorf("node.name %q: use letters, digits, '-' and '_' only", c.Node.Name))
	}
	for label, addr := range map[string]string{"listen.llbox": c.Listen.Llbox, "listen.gateway": c.Listen.Gateway} {
		if _, port, err := net.SplitHostPort(addr); err != nil || port == "" || port == "0" {
			errs = append(errs, fmt.Errorf("%s %q: want host:port", label, addr))
		}
	}
	if c.Listen.Llbox == c.Listen.Gateway {
		errs = append(errs, errors.New("listen.llbox and listen.gateway must differ (they are separate origins)"))
	}
	var err error
	if c.Network.trusted, err = parsePrefixes(c.Network.TrustedProxies); err != nil {
		errs = append(errs, fmt.Errorf("network.trusted_proxies: %w", err))
	}
	if c.Network.allow, err = parsePrefixes(c.Network.AdminAllow); err != nil {
		errs = append(errs, fmt.Errorf("network.admin_allow: %w", err))
	}
	if d := c.Network.BaseDomain; d != "" && (strings.ContainsAny(d, "/: ") || strings.HasPrefix(d, ".")) {
		errs = append(errs, fmt.Errorf("network.base_domain %q: want a bare domain like llm.example.com", d))
	}
	if u := c.Network.PublicURL; u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || pu.User != nil ||
			(pu.Path != "" && pu.Path != "/") || pu.RawQuery != "" || pu.Fragment != "" {
			errs = append(errs, fmt.Errorf("network.public_url %q: want an origin like https://llbox.example.com", u))
		} else {
			c.Network.PublicURL = strings.TrimRight(u, "/")
		}
	}
	if u := c.Mesh.URL; u != "" {
		// A path prefix is allowed (llbox behind a reverse proxy under /x).
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || pu.User != nil ||
			pu.RawQuery != "" || pu.Fragment != "" {
			errs = append(errs, fmt.Errorf("mesh.url %q: want an address like http://10.0.0.5:8470", u))
		} else {
			c.Mesh.URL = strings.TrimRight(u, "/")
		}
	}
	if !ValidUIMode(c.UI.Mode) {
		errs = append(errs, fmt.Errorf("ui.mode %q: want on, local or off", c.UI.Mode))
	}
	if c.Session.IdleTimeout.Duration > c.Session.Lifetime.Duration {
		errs = append(errs, errors.New("sessions.idle_timeout must not exceed sessions.lifetime"))
	}
	if c.History.MaxEntries < 100 {
		errs = append(errs, errors.New("history.max_entries must be at least 100"))
	}
	return errors.Join(errs...)
}

// TrustedPrefixes returns the parsed trusted proxy prefixes (after Validate).
func (n *Network) TrustedPrefixes() []netip.Prefix { return n.trusted }

// AdminAllowPrefixes returns the parsed admin allowlist (after Validate).
func (n *Network) AdminAllowPrefixes() []netip.Prefix { return n.allow }

// Load reads config.yaml at path. A missing file yields the defaults (and
// is not written; use Save for that). Unknown keys are rejected so typos
// surface instead of being silently ignored.
func Load(path string) (*Config, error) {
	c := &Config{}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) { // empty file = defaults
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Save writes the config to path atomically (temp file + rename).
func (c *Config) Save(path string) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	header := []byte("# llbox node configuration. Everything else lives in llbox.db.\n")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(header, data...), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func parsePrefixes(in []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if !strings.Contains(s, "/") {
			a, err := netip.ParseAddr(s)
			if err != nil {
				return nil, fmt.Errorf("%q: %w", s, err)
			}
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", s, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == '.':
			// hostnames like box.local → box
			return b.String()
		}
	}
	return b.String()
}

// MeshURL is the address other mesh nodes use for this node ("" = none).
func (c *Config) MeshURL() string {
	if c.Mesh.URL != "" {
		return c.Mesh.URL
	}
	return c.Network.PublicURL
}

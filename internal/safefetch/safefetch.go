// Package safefetch is the one way llbox downloads user-supplied URLs
// (recipe imports, share links, remote catalogs): HTTPS only, bounded time
// and size, and never to private, loopback or link-local addresses. The
// address check happens at dial time, on the address actually connected to,
// so DNS rebinding and redirects cannot reach internal services.
package safefetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Defaults.
const (
	DefaultTimeout  = 10 * time.Second
	DefaultMaxBytes = 1 << 20
	maxRedirects    = 3
)

// Options configures a Fetcher.
type Options struct {
	// Timeout bounds the whole request including the body (default 10 s).
	Timeout time.Duration
	// MaxBytes caps the response body after decompression (default 1 MiB).
	MaxBytes int64
	// AllowHost reports hosts (names or IP literals, without port) that may
	// resolve to private addresses and be fetched over plain http, such as
	// configured mesh peers. nil = none.
	AllowHost func(host string) bool
	// AllowAddr reports host+port pairs that may resolve to private addresses
	// and be fetched over plain http. When set, it takes precedence over
	// AllowHost so only the peer's actual port (not arbitrary services on the
	// same host) is reachable.
	AllowAddr func(host, port string) bool
	// AllowLocalHTTP permits plain http and loopback addresses for
	// localhost/127.0.0.1/[::1] hosts. For tests only.
	AllowLocalHTTP bool
}

// Fetcher downloads URLs under the package's safety rules.
type Fetcher struct {
	o      Options
	client *http.Client
}

// ErrTooLarge is returned when a body exceeds the cap.
var ErrTooLarge = errors.New("response is too large")

// New builds a Fetcher.
func New(o Options) *Fetcher {
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	f := &Fetcher{o: o}
	plain := &net.Dialer{Timeout: 5 * time.Second}
	guarded := &net.Dialer{Timeout: 5 * time.Second, Control: f.control}
	tr := &http.Transport{
		// No proxy: a proxy would receive the dial and defeat the address check.
		Proxy:                 nil,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: o.Timeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err == nil && f.addrAllowed(host, port) {
				return plain.DialContext(ctx, network, addr)
			}
			return guarded.DialContext(ctx, network, addr)
		},
	}
	f.client = &http.Client{
		Transport: tr,
		Timeout:   o.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			return f.checkURL(req.URL)
		},
	}
	return f
}

func isLocalName(h string) bool {
	h = strings.ToLower(h)
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (f *Fetcher) addrAllowed(host, port string) bool {
	if f.o.AllowLocalHTTP && isLocalName(host) {
		return true
	}
	if f.o.AllowAddr != nil {
		return f.o.AllowAddr(host, port)
	}
	return f.o.AllowHost != nil && f.o.AllowHost(host)
}

// control runs after DNS resolution with the concrete address about to be
// connected to.
func (f *Fetcher) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("refusing to connect to %q", host)
	}
	if !PublicIP(ip) {
		return errors.New("refusing to connect to a private or local address")
	}
	return nil
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "255.255.255.255/32",
		"64:ff9b::/96", "100::/64", "2001:db8::/32", "fc00::/7", "fe80::/10",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// PublicIP reports whether ip is a globally routable unicast address.
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// checkURL validates scheme and shape of u (also applied to redirects).
func (f *Fetcher) checkURL(u *url.URL) error {
	if u.User != nil {
		return errors.New("URLs with credentials are not allowed")
	}
	if u.Hostname() == "" {
		return errors.New("URL has no host")
	}
	switch u.Scheme {
	case "https":
	case "http":
		// Plain http only for test loopback and the owner's own mesh peers
		// (often reached over a LAN or VPN without TLS).
		port := u.Port()
		if port == "" {
			port = "80"
		}
		if !f.addrAllowed(u.Hostname(), port) {
			return errors.New("only https URLs are allowed")
		}
	default:
		return errors.New("only https URLs are allowed")
	}
	return nil
}

// Validate checks raw is an acceptable URL without fetching it.
func (f *Fetcher) Validate(raw string) (*url.URL, error) {
	if len(raw) > 4096 {
		return nil, errors.New("URL is too long")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid URL")
	}
	if err := f.checkURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

// StatusError is a non-200 response.
type StatusError struct{ Status int }

func (e *StatusError) Error() string { return fmt.Sprintf("server answered %d", e.Status) }

// Result is a fetched resource.
type Result struct {
	Body []byte
	URL  string // final URL after redirects
	ETag string
}

// Get fetches raw. header may be nil.
func (f *Fetcher) Get(ctx context.Context, raw string, header http.Header) (*Result, error) {
	u, err := f.Validate(raw)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "llbox")
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := f.client.Do(req)
	if err != nil {
		return nil, unwrapURLErr(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &StatusError{res.StatusCode}
	}
	if res.ContentLength > f.o.MaxBytes {
		return nil, ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, f.o.MaxBytes+1))
	if err != nil {
		return nil, unwrapURLErr(err)
	}
	if int64(len(body)) > f.o.MaxBytes {
		return nil, ErrTooLarge
	}
	return &Result{Body: body, URL: res.Request.URL.String(), ETag: res.Header.Get("ETag")}, nil
}

// unwrapURLErr drops the URL from *url.Error so messages stay short.
func unwrapURLErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return errors.New("request timed out")
		}
		return ue.Err
	}
	return err
}

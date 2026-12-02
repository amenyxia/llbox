package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/amenyxia/llbox/internal/netaddr"
)

// Encryption between nodes (DESIGN §15, "Encryption").
//
// The llbox port also speaks TLS. Its certificate is made in memory from the
// node's own ed25519 key and is never checked against a certificate
// authority: the client already knows which key the other computer has (the
// pairing code carries it, and every peer record holds it) and accepts only a
// certificate made from exactly that key. So there is nothing to set up, and
// no unknown key is ever accepted.

// Per-link encryption settings.
const (
	EncAuto   = "auto"   // encrypt unless the path is already private
	EncAlways = "always" // encrypt even on the home network or a VPN
	EncOff    = "off"    // never encrypt
)

// ValidEncryption reports whether m is one of auto, always, off.
func ValidEncryption(m string) bool { return m == EncAuto || m == EncAlways || m == EncOff }

// ErrNeedConfirm is returned when a change needs the user's explicit yes.
var ErrNeedConfirm = errors.New("Anyone between these computers can read prompts and replies.")

// selfSignedCert makes the certificate this node presents: self-signed with
// its own ed25519 key.
func (id *Identity) selfSignedCert() (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: id.ID},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(5, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, id.Pub, id.priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: id.priv}, nil
}

// TLSConfig is the server side: what the llbox port uses for connections
// that start with a TLS handshake.
func (m *Mesh) TLSConfig() (*tls.Config, error) {
	m.tlsOnce.Do(func() {
		cert, err := m.ID.selfSignedCert()
		if err != nil {
			m.tlsErr = err
			return
		}
		m.tlsCfg = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS13,
			NextProtos:   []string{"http/1.1"},
		}
	})
	return m.tlsCfg, m.tlsErr
}

// ErrWrongKey is what a connection says when the computer at the address
// presented a different key than the one it should have.
var ErrWrongKey = errors.New("this address answered, but not as the computer it should be (its encryption key is different)")

// pinnedTLS is the client side: accept the connection only when the other
// end presents a certificate made from pub, and nothing else.
func pinnedTLS(pub ed25519.PublicKey) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		NextProtos: []string{"http/1.1"},
		// Certificate authorities play no part: the key is the identity.
		// (Go still checks, during the handshake, that the server holds the
		// private key of the certificate it sent.)
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return ErrWrongKey
			}
			k, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok || !k.Equal(pub) {
				return ErrWrongKey
			}
			return nil
		},
	}
}

// transportFor returns the (cached) transport that talks TLS to a node with
// public key pub.
func (m *Mesh) transportFor(pub ed25519.PublicKey) *http.Transport {
	key := base64.StdEncoding.EncodeToString(pub)
	if t, ok := m.tlsTransports.Load(key); ok {
		return t.(*http.Transport)
	}
	t := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       pinnedTLS(pub),
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 10 * time.Minute, // cold model loads
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   8,
	}
	actual, _ := m.tlsTransports.LoadOrStore(key, t)
	return actual.(*http.Transport)
}

func (m *Mesh) tlsClient(pub ed25519.PublicKey) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: m.transportFor(pub),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// ---- never plain to the internet ----------------------------------------------

type plainOKKey struct{}

// withPlainOK marks a request context as allowed to go to a public address
// without a mesh-level encryption layer: the link is set to "off" (the
// owner's explicit choice), or the address is https:// (already encrypted).
func withPlainOK(ctx context.Context) context.Context {
	return context.WithValue(ctx, plainOKKey{}, true)
}

func plainOK(ctx context.Context) bool { v, _ := ctx.Value(plainOKKey{}).(bool); return v }

// ErrPlainToPublic is returned when something tries to send a plain request
// to the internet.
var ErrPlainToPublic = errors.New("refusing to send an unencrypted request across the internet")

// PlainTransport is the transport for connections that aren't encrypted by
// the mesh. It refuses to connect to a public address unless the request was
// allowed to (see withPlainOK). Checking the address actually connected to
// (not just the name) means a name that points somewhere else at connection
// time can't make a request leave in plain text. responseHeaderTimeout 0
// keeps the default.
func PlainTransport(responseHeaderTimeout time.Duration) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dd := *d
		if !plainOK(ctx) {
			dd.Control = func(_, address string, _ syscall.RawConn) error {
				if ap, err := netip.ParseAddrPort(address); err == nil && netaddr.IsPublicIP(ap.Addr()) {
					return ErrPlainToPublic
				}
				return nil
			}
		}
		return dd.DialContext(ctx, network, addr)
	}
	if responseHeaderTimeout > 0 {
		t.ResponseHeaderTimeout = responseHeaderTimeout
	}
	return t
}

// ---- choosing per request -----------------------------------------------------

func (m *Mesh) isPublic(ctx context.Context, host string) bool {
	if m.d.IsPublic != nil {
		return m.d.IsPublic(ctx, host)
	}
	return netaddr.IsPublicHost(ctx, host)
}

// wire is how one request reaches one address.
type wire struct {
	base   string       // what to prefix the path with
	client *http.Client // for requests whose body is read whole
	rt     http.RoundTripper
	secure bool // the connection is encrypted
	ctx    context.Context
}

// Encrypts is the whole decision, in one place: should a request to the
// plain http:// address base be encrypted by the mesh, under mode? https://
// addresses are never encrypted again (a proxy in front does that). Without
// the mesh-level encryption a request goes out in plain text only when the
// mode is off or the host is not public.
func (m *Mesh) encrypts(ctx context.Context, mode, base string) (bool, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return false, fmt.Errorf("bad address %q", base)
	}
	if u.Scheme != "http" {
		return false, nil
	}
	switch mode {
	case EncOff:
		return false, nil
	case EncAlways:
		return true, nil
	}
	return m.isPublic(ctx, u.Hostname()), nil
}

// wireFor decides how to reach base, a candidate address of a peer whose key
// is pubKey: encrypted with that key pinned, plain, or through a proxy that
// ends HTTPS.
func (m *Mesh) wireFor(ctx context.Context, mode, base, pubKey string) (wire, error) {
	enc, err := m.encrypts(ctx, mode, base)
	if err != nil {
		return wire{}, err
	}
	u, _ := url.Parse(base)
	switch {
	case enc:
		pub, err := ParsePublicKey(pubKey)
		if err != nil {
			return wire{}, errors.New("this computer's key isn't known, so the connection can't be encrypted")
		}
		t := m.transportFor(pub)
		tu := *u
		tu.Scheme = "https"
		return wire{base: strings.TrimRight(tu.String(), "/"), client: m.tlsClient(pub), rt: t, secure: true, ctx: ctx}, nil
	case u.Scheme == "https":
		return wire{base: base, client: m.plain, rt: nil, secure: true, ctx: withPlainOK(ctx)}, nil
	case mode == EncOff:
		return wire{base: base, client: m.plain, secure: false, ctx: withPlainOK(ctx)}, nil
	}
	return wire{base: base, client: m.plain, secure: false, ctx: ctx}, nil
}

// SetEncryption sets how this node talks to peer id: auto, always or off.
// Turning it off for a peer that has a public address needs confirm; without
// it ErrNeedConfirm is returned and nothing changes.
func (m *Mesh) SetEncryption(ctx context.Context, id, mode string, confirm bool) error {
	if !ValidEncryption(mode) {
		return errors.New("encryption must be auto, always or off")
	}
	p, err := m.Peer(ctx, id)
	if err != nil {
		return err
	}
	if mode == EncOff && !confirm {
		for _, a := range p.Candidates() {
			if u, err := url.Parse(a); err == nil && u.Scheme == "http" && m.isPublic(ctx, u.Hostname()) {
				return ErrNeedConfirm
			}
		}
	}
	r := m.loadRoute(ctx, p.ID)
	r.mode = mode
	r.inUse, r.inUseSecure, r.checkedAt = "", false, 0 // decided again under the new setting
	m.saveRoute(ctx, p.ID, r)
	m.plainTransport.CloseIdleConnections()
	m.peersChanged()
	select {
	case m.poke <- p.ID:
	default:
	}
	return nil
}

// PublicLinks lists the peers this node talks to without encryption over a
// public address (mode off, plain http:// address): the exposure report names
// them.
func (m *Mesh) PublicLinks(ctx context.Context) []string {
	peers, err := m.Peers(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range peers {
		if p.RevokedAt != nil || p.Encryption != EncOff {
			continue
		}
		for _, a := range p.Candidates() {
			if u, err := url.Parse(a); err == nil && u.Scheme == "http" && m.isPublic(ctx, u.Hostname()) {
				out = append(out, p.Name)
				break
			}
		}
	}
	return out
}

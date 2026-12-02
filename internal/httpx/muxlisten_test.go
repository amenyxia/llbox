package httpx

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"testing"
	"time"
)

func testCert(t *testing.T) tls.Certificate {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "t"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}

// startMux serves a handler that says whether the request came over TLS.
func startMux(t *testing.T, peek time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{testCert(t)}, MinVersion: tls.VersionTLS13}
	srv := NewServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			io.WriteString(w, "tls")
			return
		}
		io.WriteString(w, "plain")
	}), ServerOptions{})
	go srv.Serve(NewMuxListener(ln, cfg, peek))
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func get(t *testing.T, c *http.Client, url string) string {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestMuxListenerServesTLSAndPlainOnOnePort(t *testing.T) {
	addr := startMux(t, 0)
	tc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if got := get(t, http.DefaultClient, "http://"+addr+"/"); got != "plain" {
		t.Errorf("plain: %q", got)
	}
	if got := get(t, tc, "https://"+addr+"/"); got != "tls" {
		t.Errorf("tls: %q", got)
	}
	// Both again, over the same listener, to show nothing was left in a odd state.
	if got := get(t, http.DefaultClient, "http://"+addr+"/x"); got != "plain" {
		t.Errorf("plain again: %q", got)
	}
}

// A client that connects and says nothing, or starts a handshake and stops,
// neither blocks other clients nor stays connected for long.
func TestMuxListenerSilentClientsDontHang(t *testing.T) {
	addr := startMux(t, 300*time.Millisecond)

	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	half, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer half.Close()
	half.Write([]byte{0x16, 0x03, 0x01}) // the start of a TLS record, then nothing

	// Real clients are served right away while those two are waiting.
	start := time.Now()
	if got := get(t, http.DefaultClient, "http://"+addr+"/"); got != "plain" {
		t.Errorf("plain while others stall: %q", got)
	}
	tc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if got := get(t, tc, "https://"+addr+"/"); got != "tls" {
		t.Errorf("tls while others stall: %q", got)
	}
	if d := time.Since(start); d > 250*time.Millisecond {
		t.Errorf("real clients waited %v behind silent ones", d)
	}

	// The silent ones are dropped by the server after the peek timeout.
	for name, c := range map[string]net.Conn{"silent": silent, "half handshake": half} {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		begin := time.Now()
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Errorf("%s: got data", name)
		} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Errorf("%s: still connected after %v", name, time.Since(begin))
		}
	}
}

func TestMuxListenerCloseUnblocksAccept(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	m := NewMuxListener(ln, &tls.Config{}, 0)
	done := make(chan error, 1)
	go func() { _, err := m.Accept(); done <- err }()
	time.Sleep(20 * time.Millisecond)
	m.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Accept returned no error after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept still blocked after Close")
	}
}

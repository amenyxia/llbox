package safefetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// A small compressed body that inflates past the cap is refused: the limit
// is on the decompressed size.
func TestGetCapsDecompressedBody(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(make([]byte, 8<<20))
	w.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(gz.Bytes())
	}))
	defer srv.Close()
	f := New(Options{AllowLocalHTTP: true, MaxBytes: 1 << 20, Timeout: 5 * time.Second})
	if _, err := f.Get(context.Background(), srv.URL, nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("gzip bomb: %v (compressed %d bytes)", err, gz.Len())
	}
}

func TestRedirectsStayInsideTheRules(t *testing.T) {
	var target string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-target":
			http.Redirect(w, r, target, http.StatusFound)
		case "/chain1":
			http.Redirect(w, r, "/chain2", http.StatusFound)
		case "/chain2":
			http.Redirect(w, r, "/chain3", http.StatusFound)
		case "/chain3":
			http.Redirect(w, r, "/chain4", http.StatusFound)
		case "/chain4":
			http.Redirect(w, r, "/end", http.StatusFound)
		default:
			w.Write([]byte("end"))
		}
	}))
	defer srv.Close()
	f := New(Options{AllowLocalHTTP: true, Timeout: 2 * time.Second})
	for _, tc := range []struct{ name, to string }{
		{"credentials in redirect", "http://user:pw@127.0.0.1/x"},
		{"other scheme", "ftp://127.0.0.1/x"},
		{"plain http to a host that isn't allowed", "http://example.com/x"},
		{"cloud metadata over https", "https://169.254.169.254/latest"},
	} {
		target = tc.to
		if _, err := f.Get(context.Background(), srv.URL+"/to-target", nil); err == nil {
			t.Errorf("%s: followed", tc.name)
		}
	}
	// Three redirects are fine, four are not.
	if res, err := f.Get(context.Background(), srv.URL+"/chain2", nil); err != nil || string(res.Body) != "end" {
		t.Errorf("short chain: %v", err)
	}
	if _, err := f.Get(context.Background(), srv.URL+"/chain1", nil); err == nil {
		t.Error("long chain followed")
	}
}

func TestGetHonoursContext(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	f := New(Options{AllowLocalHTTP: true, Timeout: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := f.Get(ctx, srv.URL, nil); done <- err }()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled fetch succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel not honoured")
	}
}

func TestPublicIPMore(t *testing.T) {
	for ip, want := range map[string]bool{
		"192.0.0.9": false, "192.0.2.1": false, "198.51.100.7": false, "203.0.113.1": false, "2001:db8::1": false,
		"ff02::1": false, "fe80::1%eth0": false, "169.254.1.1": false, "172.31.255.255": false, "172.32.0.1": true,
		"::ffff:8.8.8.8": true, "9.9.9.9": true, "100.63.255.255": true, "100.128.0.1": true,
	} {
		if got := PublicIP(netip.MustParseAddr(ip)); got != want {
			t.Errorf("PublicIP(%s) = %v, want %v", ip, got, want)
		}
	}
	if PublicIP(netip.Addr{}) {
		t.Error("zero address is public")
	}
}

func TestAllowHostIsExactAndPlainHTTPOnly(t *testing.T) {
	f := New(Options{AllowHost: func(h string) bool { return h == "peer.lan" }})
	if _, err := f.Validate("http://peer.lan:8080/x"); err != nil {
		t.Errorf("allowed peer: %v", err)
	}
	for _, u := range []string{"http://peer.lan.evil.com/x", "http://evilpeer.lan/x", "http://PEER.LAN.x/x", "http://example.com/x"} {
		if _, err := f.Validate(u); err == nil || !strings.Contains(err.Error(), "https") {
			t.Errorf("Validate(%q): %v", u, err)
		}
	}
	// Credentials are refused even for an allowed peer.
	if _, err := f.Validate("http://u:p@peer.lan/x"); err == nil {
		t.Error("credentials accepted")
	}
}

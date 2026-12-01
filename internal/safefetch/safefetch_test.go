package safefetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPublicIP(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "::1": false, "10.0.0.1": false, "172.16.5.4": false, "192.168.1.1": false,
		"169.254.169.254": false, "fe80::1": false, "fc00::1": false, "0.0.0.0": false, "::": false,
		"100.64.0.1": false, "224.0.0.1": false, "255.255.255.255": false, "::ffff:127.0.0.1": false,
		"::ffff:10.1.1.1": false, "64:ff9b::7f00:1": false, "240.0.0.1": false, "198.18.0.1": false,
	} {
		if got := PublicIP(netip.MustParseAddr(ip)); got != want {
			t.Errorf("PublicIP(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestValidate(t *testing.T) {
	f := New(Options{})
	for _, u := range []string{
		"http://example.com/x", "ftp://example.com/x", "file:///etc/passwd", "https://user:pw@example.com/x",
		"https:///x", "javascript:alert(1)", "http://127.0.0.1/x", "//example.com/x", "", strings.Repeat("a", 5000),
	} {
		if _, err := f.Validate(u); err == nil {
			t.Errorf("Validate(%q) accepted", u)
		}
	}
	if _, err := f.Validate("https://example.com/a/b.yaml?x=1"); err != nil {
		t.Error(err)
	}
}

func TestGet(t *testing.T) {
	big := strings.Repeat("x", 3000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("ETag", `"abc"`)
			w.Write([]byte("hello"))
		case "/big":
			w.Write([]byte(big))
		case "/bigchunked":
			fl := w.(http.Flusher)
			for i := 0; i < 10; i++ {
				w.Write([]byte(big[:500]))
				fl.Flush()
			}
		case "/404":
			http.NotFound(w, r)
		case "/slow":
			<-r.Context().Done() // hold until the client gives up
		case "/redir-ok":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/redir-http":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
		case "/redir-file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/hdr":
			w.Write([]byte(r.Header.Get("Accept")))
		}
	}))
	defer srv.Close()

	f := New(Options{AllowLocalHTTP: true, MaxBytes: 2048, Timeout: 500 * time.Millisecond})
	ctx := context.Background()

	res, err := f.Get(ctx, srv.URL+"/ok", nil)
	if err != nil || string(res.Body) != "hello" || res.ETag != `"abc"` {
		t.Fatalf("ok: %v %+v", err, res)
	}
	if res, err := f.Get(ctx, srv.URL+"/redir-ok", nil); err != nil || string(res.Body) != "hello" || !strings.HasSuffix(res.URL, "/ok") {
		t.Fatalf("redirect: %v %+v", err, res)
	}
	if res, err := f.Get(ctx, srv.URL+"/hdr", http.Header{"Accept": {"application/json"}}); err != nil || string(res.Body) != "application/json" {
		t.Fatalf("header: %v %+v", err, res)
	}
	for _, p := range []string{"/big", "/bigchunked"} {
		if _, err := f.Get(ctx, srv.URL+p, nil); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", p, err)
		}
	}
	var se *StatusError
	if _, err := f.Get(ctx, srv.URL+"/404", nil); !errors.As(err, &se) || se.Status != 404 {
		t.Errorf("404: %v", err)
	}
	for _, p := range []string{"/redir-http", "/redir-file", "/loop", "/slow"} {
		if _, err := f.Get(ctx, srv.URL+p, nil); err == nil {
			t.Errorf("%s: expected error", p)
		}
	}
	if _, err := f.Get(ctx, "http://example.com/", nil); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("plain http to remote host: %v", err)
	}
}

func TestPrivateAddressBlockedAtDial(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) }))
	defer srv.Close()
	f := New(Options{Timeout: 2 * time.Second})
	_, err := f.Get(context.Background(), srv.URL, nil)
	if err == nil || !strings.Contains(err.Error(), "private or local") {
		t.Fatalf("loopback https not blocked at dial: %v", err)
	}
	// "localhost" resolves to loopback too: the check is on the address, not the name.
	_, err = f.Get(context.Background(), strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), nil)
	if err == nil || !strings.Contains(err.Error(), "private or local") {
		t.Fatalf("localhost not blocked: %v", err)
	}
	// The mesh-peer hook lifts the block for that host only (then TLS trust fails, which proves the dial went through).
	f = New(Options{Timeout: 2 * time.Second, AllowHost: func(h string) bool { return h == "127.0.0.1" }})
	_, err = f.Get(context.Background(), srv.URL, nil)
	if err == nil || strings.Contains(err.Error(), "private or local") {
		t.Fatalf("AllowHost did not permit the dial: %v", err)
	}
}

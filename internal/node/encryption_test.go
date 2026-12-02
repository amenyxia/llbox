package node

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/mesh"
)

// gateNode is a node with just enough in it to run the encryption gate.
func gateNode(mode string, trusted ...string) (http.Handler, *int) {
	n := &Node{}
	n.meshEnc.Store(&mode)
	var prefixes []netip.Prefix
	for _, p := range trusted {
		prefixes = append(prefixes, netip.MustParsePrefix(p))
	}
	reached := new(int)
	h := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*reached++
		w.WriteHeader(http.StatusNoContent)
	}), httpx.WithRequestInfo(httpx.NewClientIP(prefixes), "llbox"), n.encryptionGate)
	return h, reached
}

// What the receiving side accepts, by setting, who is calling and what a
// proxy says.
func TestEncryptionGateRequiredAndOptional(t *testing.T) {
	const (
		public  = "203.0.113.5:4000"
		private = "192.168.1.9:4000"
		vpn     = "100.101.1.2:4000"
		local   = "127.0.0.1:4000"
		proxyIP = "198.51.100.7:4000" // a public proxy that is trusted below
	)
	cases := []struct {
		name    string
		mode    string
		from    string
		hdr     map[string]string
		path    string
		trusted bool
		want    int
	}{
		{"required, public, plain", "required", public, nil, "/mesh/sync", false, 403},
		{"required, public, plain, poke", "required", public, nil, "/mesh/poke", false, 403},
		{"required, public, join", "required", public, nil, "/mesh/join", false, 403},
		{"required, public, dot-segments", "required", public, nil, "/mesh/../mesh/sync", false, 403},
		{"required, private", "required", private, nil, "/mesh/sync", false, 204},
		{"required, vpn", "required", vpn, nil, "/mesh/sync", false, 204},
		{"required, loopback (a proxy on this machine)", "required", local, nil, "/mesh/sync", false, 204},
		{"required, public, header from nobody we trust", "required", public, map[string]string{"X-Forwarded-Proto": "https"}, "/mesh/sync", false, 403},
		{"required, public, header from an untrusted proxy", "required", proxyIP, map[string]string{"X-Forwarded-Proto": "https"}, "/mesh/sync", false, 403},
		{"required, trusted proxy says https", "required", proxyIP, map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-For": "203.0.113.5"}, "/mesh/sync", true, 204},
		{"required, trusted proxy says http", "required", proxyIP, map[string]string{"X-Forwarded-Proto": "http"}, "/mesh/sync", true, 403},
		{"required, trusted proxy says nothing", "required", proxyIP, nil, "/mesh/sync", true, 403},
		{"required, public, not a mesh path", "required", public, nil, "/health", false, 204},
		{"required, public, share link", "required", public, nil, "/s/abc", false, 204},
		{"optional, public, plain", "optional", public, nil, "/mesh/sync", false, 204},
		{"optional, private", "optional", private, nil, "/mesh/sync", false, 204},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var trusted []string
			if tc.trusted {
				trusted = []string{"198.51.100.0/24"}
			}
			h, reached := gateNode(tc.mode, trusted...)
			r := httptest.NewRequest("GET", "http://x"+tc.path, nil)
			r.RemoteAddr = tc.from
			for k, v := range tc.hdr {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.want)
			}
			if tc.want == 403 {
				if *reached != 0 {
					t.Error("the request got through")
				}
				if !strings.Contains(w.Body.String(), "This computer only accepts encrypted connections from the internet.") {
					t.Errorf("message: %s", w.Body)
				}
				if !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
					t.Errorf("not JSON: %q", w.Header().Get("Content-Type"))
				}
			}
		})
	}
}

// Over TLS only /mesh/ and /health are served.
func TestEncryptionGateTLSServesOnlyMeshAndHealth(t *testing.T) {
	for path, want := range map[string]int{
		"/mesh/sync": 204, "/mesh/join": 204, "/health": 204,
		"/": 403, "/api/v2/system/info": 403, "/mcp": 403, "/s/abc": 403, "/index.html": 403,
		"/mesh/../api/v2/auth/login": 403, "/mesh/%2e%2e/api": 403,
	} {
		h, reached := gateNode("required")
		r := httptest.NewRequest("GET", "http://x"+path, nil)
		r.RemoteAddr = "203.0.113.5:4000"
		r.TLS = &tls.ConnectionState{}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s over TLS: %d, want %d", path, w.Code, want)
		}
		if want == 403 && *reached != 0 {
			t.Errorf("%s over TLS reached the handler", path)
		}
	}
	// Plain requests to the other paths are not this gate's business.
	h, _ := gateNode("required")
	r := httptest.NewRequest("GET", "http://x/api/v2/system/info", nil)
	r.RemoteAddr = "203.0.113.5:4000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Errorf("plain /api: %d", w.Code)
	}
}

// A running node answers plain HTTP and TLS on the same port; the
// certificate is its own key; over TLS nothing but /mesh/ and /health.
func TestRunningNodeSpeaksTLSOnTheLlboxPort(t *testing.T) {
	n, llbox, gateway, _ := startNode(t, "")
	tc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	get := func(c *http.Client, url string) (int, string) {
		t.Helper()
		resp, err := c.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if st, _ := get(http.DefaultClient, "http://"+llbox+"/health"); st != 200 {
		t.Errorf("plain /health: %d", st)
	}
	if st, body := get(tc, "https://"+llbox+"/health"); st != 200 || !strings.Contains(body, `"ok":true`) {
		t.Errorf("TLS /health: %d %s", st, body)
	}
	if st, _ := get(tc, "https://"+llbox+"/mesh/nothing"); st != 404 {
		t.Errorf("TLS /mesh/ is served by the mesh: %d", st)
	}
	for _, p := range []string{"/", "/api/v2/system/info", "/mcp", "/s/x"} {
		if st, _ := get(tc, "https://"+llbox+p); st != 403 {
			t.Errorf("TLS %s: %d, want refused", p, st)
		}
	}
	if st, _ := get(http.DefaultClient, "http://"+llbox+"/api/v2/system/info"); st == 403 {
		t.Error("plain /api was refused by the TLS rule")
	}
	// The gateway port stays plain: TLS there isn't an llbox TLS port.
	if _, err := tc.Get("https://" + gateway + "/health"); err == nil {
		t.Error("the gateway port speaks TLS")
	}
	conn, err := tls.Dial("tcp", llbox, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	k, ok := conn.ConnectionState().PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok || mesh.NodeID(k) != n.mesh.ID.ID {
		t.Errorf("the certificate isn't made from the node key")
	}
	shutdown(t, n)
}

// The setting is changed on this computer, written to config.yaml and takes
// effect at once.
func TestSetMeshEncryption(t *testing.T) {
	n, _, _, _ := startNode(t, "")
	if n.MeshEncryption() != config.EncryptionRequired {
		t.Fatalf("default: %s", n.MeshEncryption())
	}
	if err := n.SetMeshEncryption(context.Background(), "sometimes"); err == nil {
		t.Error("bad mode accepted")
	}
	if err := n.SetMeshEncryption(context.Background(), config.EncryptionOptional); err != nil {
		t.Fatal(err)
	}
	if n.MeshEncryption() != config.EncryptionOptional {
		t.Error("not applied")
	}
	data, _ := os.ReadFile(n.Layout.Config)
	if !strings.Contains(string(data), "encryption: optional") {
		t.Errorf("config.yaml:\n%s", data)
	}
	shutdown(t, n)
}

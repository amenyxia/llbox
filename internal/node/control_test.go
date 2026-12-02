package node

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// startShort starts a node in a short temp dir (Unix socket paths are
// limited to ~104 bytes).
func startShort(t *testing.T, extraCfg string) (n *Node, llbox string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "llb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir = filepath.Join(dir, "d")
	llbox, _ = writeConfig(t, dir, extraCfg)
	n, err = Open(context.Background(), dir, "vtest", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.Shutdown(ctx)
	})
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return n, llbox
}

func sockClient(n *Node) *http.Client {
	sock := ControlSocketPath(n.Layout.Dir)
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

func sockDo(t *testing.T, n *Node, method, path, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, "http://console"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := sockClient(n).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		k, err := res.Body.Read(buf)
		b.Write(buf[:k])
		if err != nil {
			break
		}
	}
	return res.StatusCode, []byte(b.String())
}

func TestControlSocketLifecycleAndPrincipal(t *testing.T) {
	n, llbox := startShort(t, "")
	sock := ControlSocketPath(n.Layout.Dir)
	st, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %o", st.Mode().Perm())
	}

	// The console acts as the owner...
	code, body := sockDo(t, n, "GET", "/api/v2/system/info", "")
	if code != 200 || !strings.Contains(string(body), "testnode") {
		t.Fatalf("info: %d %s", code, body)
	}
	if code, _ := sockDo(t, n, "GET", "/api/v2/accounts", ""); code != 200 {
		t.Errorf("accounts: %d", code)
	}
	// ...but not on the UI, MCP, mesh or share routes, and not as an account.
	for _, p := range []string{"/", "/mcp", "/mesh/hello", "/s/abc", "/health"} {
		if code, _ := sockDo(t, n, "GET", p, ""); code != 404 {
			t.Errorf("socket %s = %d, want 404", p, code)
		}
	}
	for _, p := range []string{"/api/v2/auth/sessions", "/api/v2/auth/password"} {
		method := "GET"
		if strings.HasSuffix(p, "password") {
			method = "POST"
		}
		if code, _ := sockDo(t, n, method, p, `{}`); code != 403 {
			t.Errorf("account-only %s = %d, want 403", p, code)
		}
	}
	if code, _ := sockDo(t, n, "POST", "/api/v2/keys", `{"name":"x"}`); code != 403 {
		t.Errorf("console key creation = %d, want 403", code)
	}
	if code, _ := sockDo(t, n, "GET", "/api/v2/nodes/other/system/info", ""); code != 403 {
		t.Errorf("console forwarding = %d, want 403", code)
	}

	// Logged as "console".
	ctx := context.Background()
	if err := n.history.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	code, body = sockDo(t, n, "GET", "/api/v2/history?actor_kind=console&limit=50", "")
	if code != 200 {
		t.Fatalf("history: %d %s", code, body)
	}
	var h struct {
		Entries []struct {
			ActorKind string `json:"actor_kind"`
			ActorName string `json:"actor_name"`
			Path      string `json:"path"`
		} `json:"entries"`
	}
	json.Unmarshal(body, &h)
	found := false
	for _, e := range h.Entries {
		if e.Path == "/api/v2/system/info" && e.ActorName == "console" && e.ActorKind == "console" {
			found = true
		}
	}
	if !found {
		t.Errorf("console request missing from history: %s", body)
	}

	// TCP can't become the console, whatever it sends.
	for _, hdr := range []map[string]string{
		nil,
		{"X-Llbox-Console": "1", "X-Console": "true", "Console": "1"},
		{"Authorization": "Bearer console", "X-Forwarded-For": "127.0.0.1"},
		{"Cookie": "llbox_session=console"},
	} {
		code, _, _ := httpDo(t, "GET", "http://"+llbox+"/api/v2/accounts", hdr, "")
		if code != 401 && code != 403 {
			t.Errorf("TCP with %v got %d", hdr, code)
		}
	}
	// /mesh and the socket path itself are not served over TCP as console.
	if code, _, _ := httpDo(t, "GET", "http://"+llbox+"/api/v2/nodes/x/system/info", nil, ""); code == 200 {
		t.Error("TCP forwarded without credentials")
	}

	// Removed on shutdown.
	shutdown(t, n)
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("socket still there after shutdown: %v", err)
	}
}

func TestControlSocketStaleFileReplaced(t *testing.T) {
	dir, _ := os.MkdirTemp("", "llb")
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir = filepath.Join(dir, "d")
	writeConfig(t, dir, "")
	if err := os.WriteFile(ControlSocketPath(dir), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(t, n)
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if code, _ := sockDo(t, n, "GET", "/api/v2/system/info", ""); code != 200 {
		t.Fatalf("code %d", code)
	}
}

func TestControlSocketPathTooLong(t *testing.T) {
	base, _ := os.MkdirTemp("", "llb")
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, strings.Repeat("x", 110))
	writeConfig(t, dir, "")
	var out syncBuf
	n, err := Open(context.Background(), dir, "v", &out)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(t, n)
	if err := n.Start(context.Background()); err != nil {
		t.Fatalf("node must still start: %v", err)
	}
	if !strings.Contains(out.String(), "control socket disabled") {
		t.Errorf("no warning in output: %q", out.String())
	}
}

func TestUIModeAtRuntime(t *testing.T) {
	n, llbox := startShort(t, "")
	base := "http://" + llbox
	if code, _, _ := httpDo(t, "GET", base+"/", nil, ""); code != 200 {
		t.Fatalf("on: / = %d", code)
	}
	if code, _ := sockDo(t, n, "PUT", "/api/v2/system/ui", `{"mode":"sideways"}`); code != 400 {
		t.Fatalf("bad mode = %d", code)
	}
	if code, _ := sockDo(t, n, "PUT", "/api/v2/system/ui", `{"mode":"off"}`); code != 200 {
		t.Fatalf("set off = %d", code)
	}
	for _, p := range []string{"/", "/api/v2/setup", "/mcp"} {
		code, _, body := httpDo(t, "GET", base+p, nil, "")
		if code != 403 || !strings.Contains(string(body), "llbox ui on") {
			t.Errorf("off: %s = %d %s", p, code, body)
		}
	}
	for _, p := range []string{"/health", "/mesh/nothing", "/s/nothing"} {
		if code, _, _ := httpDo(t, "GET", base+p, nil, ""); code == 403 {
			t.Errorf("off: %s refused", p)
		}
	}
	// The console still manages everything, and the file keeps the setting.
	if code, body := sockDo(t, n, "GET", "/api/v2/system/ui", ""); code != 200 || !strings.Contains(string(body), `"off"`) {
		t.Fatalf("get ui: %d %s", code, body)
	}
	raw, _ := os.ReadFile(n.Layout.Config)
	if !strings.Contains(string(raw), "mode: \"off\"") && !strings.Contains(string(raw), "mode: off") {
		t.Errorf("config.yaml lacks ui mode:\n%s", raw)
	}
	// Local mode: loopback direct is fine, a proxy header is not.
	sockDo(t, n, "PUT", "/api/v2/system/ui", `{"mode":"local"}`)
	if code, _, _ := httpDo(t, "GET", base+"/", nil, ""); code != 200 {
		t.Errorf("local: direct loopback = %d", code)
	}
	if code, _, _ := httpDo(t, "GET", base+"/", map[string]string{"X-Forwarded-For": "8.8.8.8"}, ""); code != 403 {
		t.Errorf("local: proxied = %d", code)
	}
	sockDo(t, n, "PUT", "/api/v2/system/ui", `{"mode":"on"}`)
	if code, _, _ := httpDo(t, "GET", base+"/", map[string]string{"X-Forwarded-For": "8.8.8.8"}, ""); code != 200 {
		t.Errorf("on again: %d", code)
	}
}

func TestUIGateTable(t *testing.T) {
	mode := ""
	h := uiGate(func() string { return mode }, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	type tc struct {
		mode, path, remote string
		hdr                map[string]string
		want               int
	}
	fwd := map[string]string{"X-Forwarded-For": "203.0.113.9"}
	var cases []tc
	for _, p := range []string{"/", "/assets/x.js", "/api/v2/system/info", "/mcp"} {
		cases = append(cases,
			tc{"on", p, "203.0.113.5:1000", nil, 200},
			tc{"on", p, "127.0.0.1:1000", fwd, 200},
			tc{"local", p, "127.0.0.1:1000", nil, 200},
			tc{"local", p, "[::1]:1000", nil, 200},
			tc{"local", p, "203.0.113.5:1000", nil, 403},
			tc{"local", p, "127.0.0.1:1000", fwd, 403},
			tc{"local", p, "127.0.0.1:1000", map[string]string{"Forwarded": "for=1.2.3.4"}, 403},
			tc{"local", p, "127.0.0.1:1000", map[string]string{"X-Real-IP": "1.2.3.4"}, 403},
			tc{"local", p, "garbage", nil, 403},
			tc{"off", p, "127.0.0.1:1000", nil, 403},
			tc{"off", p, "203.0.113.5:1000", nil, 403},
		)
	}
	for _, p := range []string{"/health", "/mesh/join", "/mesh/api/v2/x", "/s/token"} {
		for _, m := range []string{"on", "local", "off"} {
			cases = append(cases, tc{m, p, "203.0.113.5:1000", fwd, 200})
		}
	}
	// Dot-segments and encodings can't borrow an exempt prefix.
	cases = append(cases,
		tc{"off", "/s/../api/v2/system/info", "203.0.113.5:1", nil, 403},
		tc{"off", "/mesh/../mcp", "203.0.113.5:1", nil, 403},
	)
	for _, c := range cases {
		mode = c.mode
		req := httptest.NewRequest("GET", "http://x"+c.path, nil)
		req.RemoteAddr = c.remote
		for k, v := range c.hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s %s from %s %v = %d, want %d", c.mode, c.path, c.remote, c.hdr, rec.Code, c.want)
		}
	}
}

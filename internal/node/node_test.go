package node

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/history"
)

// syncBuf is a goroutine-safe writer (the node logs from server goroutines).
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var setupCodeRE = regexp.MustCompile(`\b[0-9A-Z]{4}(?:-[0-9A-Z]{4}){3}\b`)

// handedOut remembers every address freeAddr returned in this process. The
// port is free only until the listener is closed, so without this two
// callers (the llbox and gateway ports of one node, or of two nodes that
// have not started yet) could be given the same one.
var (
	handedOutMu sync.Mutex
	handedOut   = map[string]bool{}
)

func freeAddr(t *testing.T) string {
	t.Helper()
	for range 100 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		ln.Close()
		handedOutMu.Lock()
		taken := handedOut[addr]
		handedOut[addr] = true
		handedOutMu.Unlock()
		if !taken {
			return addr
		}
	}
	t.Fatal("no free port that was not already handed out")
	return ""
}

// writeConfig writes config.yaml with a free port pair plus extra YAML.
func writeConfig(t *testing.T, dir, extra string) (llbox, gateway string) {
	t.Helper()
	llbox, gateway = freeAddr(t), freeAddr(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	y := fmt.Sprintf("node: {name: testnode}\nlisten: {llbox: %q, gateway: %q}\n%s", llbox, gateway, extra)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	return
}

// startNode opens and starts a node in a fresh dir configured with free ports.
func startNode(t *testing.T, extraCfg string) (n *Node, llbox, gateway string, stderr *syncBuf) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	llbox, gateway = writeConfig(t, dir, extraCfg)
	stderr = &syncBuf{}
	n, err := Open(context.Background(), dir, "vtest", stderr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // safety net if the test bails out before shutting down
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		n.Shutdown(ctx)
	})
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return n, llbox, gateway, stderr
}

func shutdown(t *testing.T, n *Node) time.Duration {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if err := n.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	return time.Since(start)
}

func httpDo(t *testing.T, method, url string, hdr map[string]string, body string) (int, http.Header, []byte) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, b
}

func errCode(b []byte) string {
	var v struct{ Error struct{ Code string } }
	_ = json.Unmarshal(b, &v)
	return v.Error.Code
}

func TestOpenFreshDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	var out syncBuf
	n, err := Open(context.Background(), dir, "v1.2.3", &out)
	if err != nil {
		t.Fatal(err)
	}
	if n.Version != "v1.2.3" || n.Layout.Dir != dir {
		t.Errorf("node = %+v", n)
	}

	// Defaults are persisted so users have a file to edit, and it is valid.
	cfgPath := filepath.Join(dir, "config.yaml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config.yaml not written: %v", err)
	}
	if !strings.Contains(string(raw), "127.0.0.1:8470") {
		t.Errorf("config = %s", raw)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{
			dir:                                     0o700,
			cfgPath:                                 0o600,
			filepath.Join(dir, "llbox.db"):          0o600,
			filepath.Join(dir, "logs"):              0o700,
			filepath.Join(dir, "logs", "llbox.log"): 0o600,
		} {
			st, err := os.Stat(path)
			if err != nil {
				t.Errorf("%s: %v", path, err)
				continue
			}
			if st.Mode().Perm() != want {
				t.Errorf("%s mode = %o, want %o", path, st.Mode().Perm(), want)
			}
		}
	}

	// The setup code goes to the console writer, and only there.
	code := setupCodeRE.FindString(out.String())
	if code == "" {
		t.Fatalf("no setup code in console output: %q", out.String())
	}
	if !strings.Contains(out.String(), "setup-code") {
		t.Errorf("console output lacks recovery hint: %q", out.String())
	}
	shutdown(t, n)
	log, err := os.ReadFile(filepath.Join(dir, "logs", "llbox.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), code) {
		t.Error("setup code leaked into the log file")
	}
	if !strings.Contains(string(log), "setup required") {
		t.Errorf("log = %s", log)
	}
}

func TestOpenKeepsExistingConfig(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	writeConfig(t, dir, "history: {max_entries: 777}\n")
	before, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	n, err := Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(t, n)
	after, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if !bytes.Equal(before, after) {
		t.Errorf("existing config.yaml was rewritten:\n%s", after)
	}
	if n.Config.History.MaxEntries != 777 {
		t.Errorf("max_entries = %d", n.Config.History.MaxEntries)
	}
}

func TestSecondOpenFailsWhileRunning(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	n, err := Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(context.Background(), dir, "v", &syncBuf{})
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second Open err = %v", err)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("pid %d", os.Getpid())) {
		t.Errorf("error should name the holder: %v", err)
	}
	// The failed attempt must not have disturbed the first node's lock...
	if _, err := Open(context.Background(), dir, "v", &syncBuf{}); err == nil {
		t.Fatal("lock lost after a failed Open")
	}
	// ...and shutting down releases it.
	shutdown(t, n)
	n2, err := Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatalf("Open after Shutdown: %v", err)
	}
	shutdown(t, n2)
}

func TestOpenFailureReleasesLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("listen: {llbox: nonsense}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), dir, "v", &syncBuf{}); err == nil || !strings.Contains(err.Error(), "listen.llbox") {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(cfg, []byte("node: {name: ok}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatalf("lock leaked by failed Open: %v", err)
	}
	shutdown(t, n)
}

func TestHealthOnBothPorts(t *testing.T) {
	n, llbox, gateway, _ := startNode(t, "")
	for name, addr := range map[string]string{"llbox": llbox, "gateway": gateway} {
		status, hdr, body := httpDo(t, "GET", "http://"+addr+"/health", nil, "")
		if status != 200 || !strings.Contains(string(body), `"ok":true`) {
			t.Errorf("%s /health: %d %s", name, status, body)
		}
		if !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
			t.Errorf("%s content-type %q", name, hdr.Get("Content-Type"))
		}
	}
	shutdown(t, n)
	// Ports are released after shutdown.
	for _, addr := range []string{llbox, gateway} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Errorf("port %s not released: %v", addr, err)
			continue
		}
		ln.Close()
	}
}

func TestPortsAreSeparateOrigins(t *testing.T) {
	_, llbox, gateway, _ := startNode(t, "")

	// llbox port: UI, API, mesh stub with hardening headers.
	status, hdr, body := httpDo(t, "GET", "http://"+llbox+"/", nil, "")
	if status != 200 || !strings.Contains(string(body), "<html") {
		t.Errorf("UI: %d %.60s", status, body)
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Content-Security-Policy") == "" {
		t.Errorf("UI headers: %v", hdr)
	}
	status, _, body = httpDo(t, "GET", "http://"+llbox+"/api/v2/setup", nil, "")
	if status != 200 || !strings.Contains(string(body), `"needed":true`) {
		t.Errorf("setup status: %d %s", status, body)
	}
	status, _, body = httpDo(t, "GET", "http://"+llbox+"/api/v2/unknown", nil, "")
	if status != 404 || errCode(body) != "not_found" {
		t.Errorf("unknown API path: %d %s", status, body)
	}
	status, _, body = httpDo(t, "GET", "http://"+llbox+"/mesh/anything", nil, "")
	if status != 404 || errCode(body) != "not_found" {
		t.Errorf("mesh stub: %d %s", status, body)
	}
	status, _, _ = httpDo(t, "POST", "http://"+llbox+"/health", nil, "")
	if status == 200 {
		t.Error("POST /health should not succeed")
	}

	// gateway port: no UI, no management API.
	for _, p := range []string{"/", "/api/v2/setup", "/mesh/x"} {
		status, _, body = httpDo(t, "GET", "http://"+gateway+p, nil, "")
		if status != 404 || errCode(body) != "no_route" {
			t.Errorf("gateway %s: %d %s", p, status, body)
		}
	}
	// Model routes exist on the gateway and need a key.
	if status, _, body = httpDo(t, "GET", "http://"+gateway+"/v1/models", nil, ""); status != 401 {
		t.Errorf("gateway /v1/models without key: %d %s", status, body)
	}
}

func TestAdminAllowBlocksUIAndAPIButNotMesh(t *testing.T) {
	_, llbox, gateway, _ := startNode(t, "network: {admin_allow: [\"10.0.0.0/8\"]}\n")

	// The test client is 127.0.0.1: outside the allowlist.
	for _, p := range []string{"/", "/api/v2/setup", "/api/v2/auth/me", "/assets/app.js"} {
		status, hdr, body := httpDo(t, "GET", "http://"+llbox+p, nil, "")
		if status != 403 || errCode(body) != "forbidden_network" {
			t.Errorf("%s: %d %s", p, status, body)
		}
		if hdr.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: blocked response lacks security headers", p)
		}
	}
	// Mesh is exempt: it reaches the handler (a 404 from the stub, not 403).
	status, _, body := httpDo(t, "GET", "http://"+llbox+"/mesh/hello", nil, "")
	if status != 404 || errCode(body) != "not_found" {
		t.Errorf("/mesh/: %d %s", status, body)
	}
	// A client the trusted loopback proxy says is inside the allowlist gets in.
	status, _, _ = httpDo(t, "GET", "http://"+llbox+"/api/v2/setup", map[string]string{"X-Forwarded-For": "10.2.3.4"}, "")
	if status != 200 {
		t.Errorf("allowed client: %d", status)
	}
	// ...but one claiming an outside address through the same proxy does not.
	status, _, _ = httpDo(t, "GET", "http://"+llbox+"/api/v2/setup", map[string]string{"X-Forwarded-For": "203.0.113.9"}, "")
	if status != 403 {
		t.Errorf("outside client via proxy: %d", status)
	}
	// admin_allow only guards the llbox port.
	status, _, _ = httpDo(t, "GET", "http://"+gateway+"/health", nil, "")
	if status != 200 {
		t.Errorf("gateway /health: %d", status)
	}
}

func TestAdminAllowIgnoresSpoofedForwardedFor(t *testing.T) {
	// With no trusted proxies, X-Forwarded-For must be ignored entirely.
	_, llbox, _, _ := startNode(t, "network: {admin_allow: [\"10.0.0.0/8\"], trusted_proxies: []}\n")
	status, _, body := httpDo(t, "GET", "http://"+llbox+"/api/v2/setup", map[string]string{"X-Forwarded-For": "10.2.3.4"}, "")
	if status != 403 || errCode(body) != "forbidden_network" {
		t.Errorf("spoofed XFF accepted: %d %s", status, body)
	}
}

func TestEndToEndSetupAndHistory(t *testing.T) {
	n, llbox, gateway, stderr := startNode(t, "")
	code := setupCodeRE.FindString(stderr.String())
	if code == "" {
		t.Fatalf("no setup code: %q", stderr.String())
	}
	base := "http://" + llbox

	// Complete first-run setup with the console code.
	status, hdr, body := httpDo(t, "POST", base+"/api/v2/setup", nil,
		fmt.Sprintf(`{"code":%q,"username":"root","password":"correct horse battery"}`, strings.ToLower(code)))
	if status != 200 {
		t.Fatalf("setup: %d %s", status, body)
	}
	var cookie string
	for _, c := range (&http.Response{Header: hdr}).Cookies() {
		if c.Name == "llbox_session" {
			cookie = c.Name + "=" + c.Value
		}
	}
	if cookie == "" {
		t.Fatal("no session cookie")
	}

	status, _, body = httpDo(t, "GET", base+"/api/v2/system/info", map[string]string{"Cookie": cookie}, "")
	if status != 200 {
		t.Fatalf("system info: %d %s", status, body)
	}
	var info struct {
		Node, Version string
		Schema        int
		Listen        struct{ Llbox, Gateway string }
		OS            string
	}
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatal(err)
	}
	if info.Node != "testnode" || info.Version != "vtest" || info.Schema < 1 || info.Listen.Llbox != llbox || info.Listen.Gateway != gateway || info.OS != runtime.GOOS {
		t.Errorf("info = %+v", info)
	}

	// Exposure sees the request through the middleware chain.
	status, _, body = httpDo(t, "GET", base+"/api/v2/system/exposure", map[string]string{"Cookie": cookie}, "")
	if status != 200 || !strings.Contains(string(body), "loopback_only") {
		t.Errorf("exposure: %d %s", status, body)
	}

	// Health probes and static UI are not recorded; API calls are. Anonymous
	// 404s (scanner noise, e.g. the unauthenticated gateway probe) are
	// filtered so they can't flush real entries out of the history.
	httpDo(t, "GET", base+"/health", nil, "")
	httpDo(t, "GET", base+"/", nil, "")
	httpDo(t, "GET", "http://"+gateway+"/v1/models", nil, "")
	httpDo(t, "GET", "http://"+gateway+"/health", nil, "")
	if err := n.history.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, _, body = httpDo(t, "GET", base+"/api/v2/history?limit=100", map[string]string{"Cookie": cookie}, "")
	if status != 200 {
		t.Fatalf("history: %d %s", status, body)
	}
	var hist struct {
		Entries []struct{ Port, Path, Operation, ActorName string }
	}
	if err := json.Unmarshal(body, &hist); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range hist.Entries {
		seen[e.Port+" "+e.Path] = true
		if e.Path == "/health" || e.Path == "/" {
			t.Errorf("unexpected entry for %s %s", e.Port, e.Path)
		}
	}
	for _, want := range []string{"llbox /api/v2/setup", "llbox /api/v2/system/info"} {
		if !seen[want] {
			t.Errorf("history lacks %q: %v", want, seen)
		}
	}
	if seen["gateway /v1/models"] {
		t.Error("anonymous gateway 404 should be filtered as noise")
	}

	// Setup is complete: a restart does not print a new code.
	shutdown(t, n)
	var out2 syncBuf
	n2, err := Open(context.Background(), n.Layout.Dir, "v", &out2)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(t, n2)
	if c := setupCodeRE.FindString(out2.String()); c != "" {
		t.Errorf("setup code printed after setup: %q", out2.String())
	}
	// History persisted across the restart (Shutdown flushes).
	if es, err := n2.history.Query(context.Background(), historyQueryAll()); err != nil || len(es) == 0 {
		t.Errorf("history after restart: %d entries, err %v", len(es), err)
	}
}

func TestShutdownIsPromptWithOpenEventStream(t *testing.T) {
	n, llbox, _, stderr := startNode(t, "")
	code := setupCodeRE.FindString(stderr.String())
	status, hdr, body := httpDo(t, "POST", "http://"+llbox+"/api/v2/setup", nil,
		fmt.Sprintf(`{"code":%q,"username":"root","password":"correct horse battery"}`, code))
	if status != 200 {
		t.Fatalf("setup: %d %s", status, body)
	}
	var cookie *http.Cookie
	for _, c := range (&http.Response{Header: hdr}).Cookies() {
		cookie = c
	}

	req, _ := http.NewRequest("GET", "http://"+llbox+"/api/v2/stream", nil)
	req.AddCookie(cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("stream status %d", res.StatusCode)
	}
	done := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, res.Body); done <- err }()

	// Also keep an idle keep-alive connection around.
	httpDo(t, "GET", "http://"+llbox+"/health", nil, "")

	d := shutdown(t, n)
	if d > 3*time.Second {
		t.Errorf("shutdown took %v with an SSE client attached", d)
	}
	select {
	case <-done: // the stream was terminated server-side
	case <-time.After(3 * time.Second):
		t.Error("event stream still open after Shutdown")
	}
}

func TestStartPortConflict(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	_, gw := writeConfig(t, dir, "")
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	// Rewrite the config so the llbox port is taken.
	y := fmt.Sprintf("node: {name: testnode}\nlisten: {llbox: %q, gateway: %q}\n", busy.Addr().String(), gw)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	err = n.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "llbox port") {
		t.Fatalf("Start err = %v", err)
	}
	shutdown(t, n)

	// Gateway port taken: the already-bound llbox listener must be released.
	llbox := freeAddr(t)
	busyGW, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busyGW.Close()
	y = fmt.Sprintf("node: {name: testnode}\nlisten: {llbox: %q, gateway: %q}\n", llbox, busyGW.Addr().String())
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err = Open(context.Background(), dir, "v", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	err = n.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "gateway port") {
		t.Fatalf("Start err = %v", err)
	}
	shutdown(t, n)
	ln, err := net.Listen("tcp", llbox)
	if err != nil {
		t.Fatalf("llbox listener leaked after failed Start: %v", err)
	}
	ln.Close()
}

func historyQueryAll() history.Query { return history.Query{Limit: 1000} }

func TestNoiseFilter(t *testing.T) {
	var got []history.Entry
	f := noiseFilter{recorderFunc(func(e history.Entry) { got = append(got, e) })}
	for _, e := range []history.Entry{
		{ActorKind: "anonymous", Status: 404, Operation: "gateway.no_route"}, // drop
		{ActorKind: "", Status: 401, Operation: "keys.list"},                 // drop
		{ActorKind: "anonymous", Status: 429, Operation: ""},                 // drop
		{ActorKind: "anonymous", Status: 401, Operation: "auth.login"},       // keep: failed sign-in
		{ActorKind: "anonymous", Status: 401, Operation: "setup.complete"},   // keep
		{ActorKind: "account", Status: 404, Operation: "keys.revoke"},        // keep: authenticated
		{ActorKind: "anonymous", Status: 200, Operation: "setup.status"},     // keep
	} {
		f.Record(e)
	}
	if len(got) != 4 {
		t.Fatalf("kept %d entries, want 4: %+v", len(got), got)
	}
}

type recorderFunc func(history.Entry)

func (f recorderFunc) Record(e history.Entry) { f(e) }

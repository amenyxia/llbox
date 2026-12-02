package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/store"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/node"
	"github.com/amenyxia/llbox/internal/svc"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func freePort(t *testing.T) string {
	t.Helper()
	_, p, _ := net.SplitHostPort(freeAddr(t))
	return p
}

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "llb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return filepath.Join(d, "w")
}

var workerLineRE = regexp.MustCompile(`llbox join (llbox-pair:\S+)`)

// workerCode makes a worker code on the member at dir.
func workerCode(t *testing.T, dir string, extra ...string) string {
	t.Helper()
	args := append([]string{"link", "invite", "--worker", "--data-dir", dir}, extra...)
	code, out, errs := exec(args...)
	m := workerLineRE.FindStringSubmatch(out)
	if code != 0 || m == nil {
		t.Fatalf("invite: %d %s %s", code, out, errs)
	}
	return m[1]
}

type runningWorker struct {
	dir    string
	out    *lockedBuf
	cancel context.CancelFunc
	done   chan error
}

func (w *runningWorker) stop(t *testing.T) {
	t.Helper()
	w.cancel()
	select {
	case err := <-w.done:
		if err != nil {
			t.Errorf("worker command: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the worker command didn't stop")
	}
}

func startWorkerCommand(t *testing.T, code string, o joinOptions) *runningWorker {
	t.Helper()
	w := &runningWorker{dir: o.DataDir, out: &lockedBuf{}, done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	o.Code, o.Foreground, o.WaitFor = code, true, 30*time.Second
	go func() { w.done <- runJoin(ctx, w.out, w.out, o) }()
	t.Cleanup(cancel)
	return w
}

func (w *runningWorker) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-w.done:
			t.Fatalf("the worker command ended (%v) before printing %q:\n%s", err, text, w.out.String())
		default:
		}
		if strings.Contains(w.out.String(), text) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q:\n%s", text, w.out.String())
}

// `llbox worker <code> --foreground` against a real member node: the worker
// configures itself, links and shows up as an online worker.
func TestJoinWorkerForeground(t *testing.T) {
	member := startNodeNamed(t, "alpha", "self")
	port := freePort(t)
	code := workerCode(t, member, "--name", "vps", "--port", port)

	w := startWorkerCommand(t, code, joinOptions{DataDir: shortDir(t), Yes: true})
	w.waitFor(t, "Linked: this computer is now a worker for alpha")
	if strings.Contains(w.out.String(), "One problem") {
		t.Fatalf("a reachable worker was reported unreachable:\n%s", w.out.String())
	}

	// What it wrote.
	c, err := config.Load(filepath.Join(w.dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Node.Name != "vps" || c.UI.Mode != "off" || c.Listen.Llbox != "0.0.0.0:"+port {
		t.Fatalf("config: name %q ui %q listen %q", c.Node.Name, c.UI.Mode, c.Listen.Llbox)
	}
	if len(c.MeshAddresses()) != 0 {
		t.Fatalf("an address was invented: %v", c.MeshAddresses())
	}

	// The member shows it as an online worker, at the address it joined from.
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, out, _ := exec("link", "list", "--data-dir", member)
		if strings.Contains(out, "vps") && strings.Contains(out, "online") && strings.Contains(out, "http://127.0.0.1:"+port) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("link list:\n%s", out)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, out, _ := exec("status", "--data-dir", member); !strings.Contains(out, "vps (worker)") {
		t.Fatalf("status:\n%s", out)
	}
	// On the worker itself: no model address.
	code2, out, errs := exec("status", "--data-dir", w.dir)
	if code2 != 0 || strings.Contains(out, "Model address") || !strings.Contains(out, "worker for alpha") {
		t.Fatalf("worker status: %d %s %s", code2, out, errs)
	}
	if _, out, _ := exec("status", "--json", "--data-dir", w.dir); strings.Contains(out, `"gateway_url": "http`) {
		t.Fatalf("the worker reports a gateway:\n%s", out)
	}

	// Already linked: refused, with where to look.
	err = runJoin(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, joinOptions{Code: workerCode(t, member), DataDir: w.dir, Foreground: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "already linked to alpha") || !strings.Contains(err.Error(), "llbox status") || !strings.Contains(err.Error(), "llbox link remove") {
		t.Fatalf("second run: %v", err)
	}
	w.stop(t)
	// Not running any more: still refused (from its database).
	err = runJoin(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, joinOptions{Code: workerCode(t, member), DataDir: w.dir, Foreground: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "already linked to alpha") {
		t.Fatalf("run after stopping: %v", err)
	}
}

// A worker the members can't reach is still paired: it keeps a connection
// open to them, and says so (and that opening the port is faster).
func TestJoinWorkerUnreachable(t *testing.T) {
	member := startNodeNamed(t, "alpha", "self")
	code := workerCode(t, member, "--name", "far", "--port", freePort(t), "--address", "http://127.0.0.1:1")
	w := startWorkerCommand(t, code, joinOptions{DataDir: shortDir(t), Yes: true})
	w.waitFor(t, "keeps a connection open to them instead")
	out := w.out.String()
	for _, s := range []string{"Linked: this computer is now a worker for alpha", "Your computers can't reach this worker directly", "opening port 1 is faster"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "One problem") {
		t.Errorf("a worker that is connected is reported as a problem:\n%s", out)
	}
	if _, list, _ := exec("link", "list", "--data-dir", member); !strings.Contains(list, "far") {
		t.Errorf("the member doesn't list it:\n%s", list)
	}
	w.stop(t)
}

func TestJoinWorkerChecksTheCodeAndExistingSettings(t *testing.T) {
	member := startNodeNamed(t, "alpha", "self")
	ctx := context.Background()
	var out bytes.Buffer
	// Not a code.
	if err := runJoin(ctx, &out, &out, joinOptions{Code: "garbage", DataDir: shortDir(t), Foreground: true, Yes: true}); err == nil {
		t.Fatal("garbage accepted")
	}
	if code, _, errs := exec("join", "--data-dir", shortDir(t)); code != 2 || !strings.Contains(errs, "usage: llbox join <code>") {
		t.Fatalf("no code: %d %s", code, errs)
	}

	// An existing config is shown and confirmed; saying no changes nothing.
	dir := shortDir(t)
	os.MkdirAll(dir, 0o700)
	cfg := filepath.Join(dir, "config.yaml")
	orig := "# mine\nnode: {name: laptop}\nui: {mode: local}\n"
	os.WriteFile(cfg, []byte(orig), 0o600)
	wcode := workerCode(t, member, "--name", "vps", "--port", freePort(t))
	var asked string
	out.Reset()
	err := runJoin(ctx, &out, &out, joinOptions{Code: wcode, DataDir: dir, Foreground: true, Interactive: true,
		Confirm: func(q string) bool { asked = q; return false }})
	if err == nil || !strings.Contains(err.Error(), "cancelled") || asked == "" {
		t.Fatalf("declined: %v (asked %q)", err, asked)
	}
	for _, s := range []string{"already has settings", "laptop -> vps", "local -> off"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("the summary lacks %q:\n%s", s, out.String())
		}
	}
	if b, _ := os.ReadFile(cfg); string(b) != orig {
		t.Fatalf("config changed after saying no:\n%s", b)
	}
	// Yes: changed, comments kept, and it joins.
	w := startWorkerCommand(t, wcode, joinOptions{DataDir: dir, Interactive: true, Confirm: func(string) bool { return true }})
	w.waitFor(t, "Linked: this computer is now a worker for alpha")
	if b, _ := os.ReadFile(cfg); !strings.Contains(string(b), "# mine") || !strings.Contains(string(b), "name: vps") {
		t.Fatalf("config after yes:\n%s", b)
	}
	w.stop(t)
}

// Without --foreground it installs the service (never for real in a test) and
// joins through the node that service runs.
func TestJoinWorkerInstallsAService(t *testing.T) {
	member := startNodeNamed(t, "alpha", "self")
	dir := shortDir(t)
	var got svc.InstallOptions
	var started *node.Node
	old, oldCheck := installService, checkService
	checkService = func(svc.InstallOptions) error { return nil }
	installService = func(o svc.InstallOptions) (*svc.Result, error) {
		got = o
		n, err := node.Open(context.Background(), o.DataDir, "vtest", &bytes.Buffer{})
		if err != nil {
			return nil, err
		}
		if err := n.Start(context.Background()); err != nil {
			return nil, err
		}
		started = n
		return &svc.Result{Manager: "test", DataDir: o.DataDir}, nil
	}
	t.Cleanup(func() {
		installService, checkService = old, oldCheck
		if started != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			started.Shutdown(ctx)
		}
	})
	var out lockedBuf
	err := runJoin(context.Background(), &out, &out, joinOptions{Code: workerCode(t, member, "--port", freePort(t)), DataDir: dir, Yes: true, RunAs: "someone", WaitFor: 30 * time.Second})
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if runtime.GOOS == "linux" && !strings.Contains(out.String(), "enable-linger") {
		t.Fatalf("no word about logging out:\n%s", out.String())
	}
	if got.DataDir != dir || got.RunAs != "someone" {
		t.Fatalf("install options: %+v", got)
	}
	if !strings.Contains(out.String(), "Installed llbox as a background service") || !strings.Contains(out.String(), "worker for alpha") {
		t.Fatalf("output:\n%s", out.String())
	}
	// A service that can't work here is found out before anything is written.
	checkService = func(svc.InstallOptions) error { return errors.New("no session") }
	untouched := shortDir(t)
	err = runJoin(context.Background(), &out, &out, joinOptions{Code: workerCode(t, member), DataDir: untouched, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "no session") || exists(paths.In(untouched).Config) {
		t.Fatalf("check: %v (config written: %v)", err, exists(paths.In(untouched).Config))
	}
	checkService = func(svc.InstallOptions) error { return nil }
	// An already installed service is explained, not clobbered.
	installService = func(svc.InstallOptions) (*svc.Result, error) { return nil, svc.ErrAlreadyInstalled }
	err = runJoin(context.Background(), &out, &out, joinOptions{Code: workerCode(t, member), DataDir: shortDir(t), Yes: true})
	if err == nil || !strings.Contains(err.Error(), "already installed as a service") {
		t.Fatalf("already installed: %v", err)
	}
}

// Replacing a computer's own accounts is never done without a yes: with
// nobody to ask and no --yes, the join stops before changing anything.
func TestJoinMemberWontReplaceAccountsSilently(t *testing.T) {
	dir := shortDir(t)
	n, err := node.Open(context.Background(), dir, "test", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	n.Shutdown(context.Background())
	db, err := store.Open(context.Background(), paths.In(dir).Database, store.NoMigrate())
	if err != nil {
		t.Fatal(err)
	}
	db.ExecContext(context.Background(), `INSERT INTO accounts(id, username, password_hash, role, created_at, updated_at) VALUES('a1','me','x','owner',1,1)`)
	db.Close()
	pc := `{"u":"http://127.0.0.1:1","n":"node-x","s":"secret"}`
	code := "llbox-pair:" + base64.RawURLEncoding.EncodeToString([]byte(pc))
	var out bytes.Buffer
	err = runJoin(context.Background(), &out, &out, joinOptions{Code: code, DataDir: dir, Foreground: true})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
}

package proc

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestMain doubles as a helper process: tests re-exec the test binary with
// LLBOX_PROC_HELPER set so child behavior is identical on every OS.
func TestMain(m *testing.M) {
	switch os.Getenv("LLBOX_PROC_HELPER") {
	case "":
		os.Exit(m.Run())
	case "echo": // stdout, stderr, exit code from $HELPER_CODE
		fmt.Println("out1")
		fmt.Fprintln(os.Stderr, "err1")
		fmt.Print("partial")
		code, _ := strconv.Atoi(os.Getenv("HELPER_CODE"))
		os.Exit(code)
	case "sleep":
		fmt.Println("ready")
		time.Sleep(time.Minute)
	case "term": // handles TERM gracefully
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGTERM, os.Interrupt)
		fmt.Println("ready")
		<-c
		fmt.Println("graceful")
		os.Exit(0)
	case "ignore": // ignores TERM/INT
		signal.Ignore(syscall.SIGTERM, os.Interrupt)
		fmt.Println("ready")
		time.Sleep(time.Minute)
	case "spawn": // starts a grandchild sleeper and prints its pid
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "LLBOX_PROC_HELPER=sleep")
		if err := c.Start(); err != nil {
			os.Exit(2)
		}
		fmt.Println("child", c.Process.Pid)
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func helper(t *testing.T, mode string, env map[string]string) *Process {
	t.Helper()
	e := map[string]string{"LLBOX_PROC_HELPER": mode}
	for k, v := range env {
		e[k] = v
	}
	p, err := Start(Spec{Name: mode, Argv: []string{os.Args[0]}, Env: e})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop("KILL", 0) })
	return p
}

func waitLine(t *testing.T, p *Process, prefix string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, l := range p.Tail(100) {
			if strings.HasPrefix(l, prefix) {
				return l
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no line %q; tail=%v", prefix, p.Tail(100))
	return ""
}

func waitDone(t *testing.T, p *Process) {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("process did not exit")
	}
}

func TestExitCodesAndOutput(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "p.log")
	var mu sync.Mutex
	var got []string
	p, err := Start(Spec{Name: "echo", Argv: []string{os.Args[0]}, LogPath: log,
		Env: map[string]string{"LLBOX_PROC_HELPER": "echo", "HELPER_CODE": "3"}})
	if err != nil {
		t.Fatal(err)
	}
	p.OnLine(func(l string) { mu.Lock(); got = append(got, l); mu.Unlock() })
	waitDone(t, p)
	if p.PID() <= 0 {
		t.Fatal("pid")
	}
	if err := p.ExitErr(); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("exit err %v", err)
	}
	tail := p.Tail(10)
	joined := strings.Join(tail, "|")
	for _, w := range []string{"out1", "err1", "partial"} {
		if !strings.Contains(joined, w) {
			t.Fatalf("tail %q missing %s", joined, w)
		}
	}
	if len(p.Tail(2)) != 2 {
		t.Fatalf("Tail(2)=%v", p.Tail(2))
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "out1") || !strings.Contains(string(b), "err1") {
		t.Fatalf("log file %q", b)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(log); st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode())
		}
	}
	// OnLine registered after start may miss early lines but never duplicates.
	mu.Lock()
	if len(got) > 3 {
		t.Fatalf("got %v", got)
	}
	mu.Unlock()

	p0 := helper(t, "echo", map[string]string{"HELPER_CODE": "0"})
	waitDone(t, p0)
	if p0.ExitErr() != nil {
		t.Fatal(p0.ExitErr())
	}
}

func TestOnLineAndRing(t *testing.T) {
	o := &output{}
	var n atomic.Int32
	o.subscribe(func(string) { n.Add(1) })
	for i := 0; i < 2500; i++ {
		fmt.Fprintf(o, "line %d\n", i)
	}
	if n.Load() != 2500 {
		t.Fatalf("subscriber got %d", n.Load())
	}
	tl := o.tail(5000)
	if len(tl) != ringLines || tl[len(tl)-1] != "line 2499" || tl[0] != "line 1500" {
		t.Fatalf("ring %d %q %q", len(tl), tl[0], tl[len(tl)-1])
	}
}

func TestStartErrors(t *testing.T) {
	if _, err := Start(Spec{}); err == nil {
		t.Fatal("empty argv")
	}
	if _, err := Start(Spec{Argv: []string{"/definitely/not/here"}}); err == nil {
		t.Fatal("missing binary")
	}
	if _, err := Start(Spec{Argv: []string{os.Args[0]}, LogPath: "/nonexistent-dir/x.log"}); err == nil {
		t.Fatal("bad log path")
	}
	p := helper(t, "sleep", nil)
	if err := p.Stop("HUP", time.Second); err == nil {
		t.Fatal("unsupported signal accepted")
	}
}

func TestStopKillsChildTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses pgid kill semantics")
	}
	p := helper(t, "spawn", nil)
	line := waitLine(t, p, "child ")
	pid, _ := strconv.Atoi(strings.TrimPrefix(line, "child "))
	if !pidAlive(pid) {
		t.Fatal("grandchild not running")
	}
	// The spawner ignores nothing, so TERM kills it, but the grandchild only
	// dies because the signal goes to the whole group.
	if err := p.Stop("TERM", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid)
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if !pidAlive(pid) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("pid %d still alive", pid)
}

func TestStopShellBackgroundChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	p, err := Start(Spec{Argv: []string{"sh", "-c", "sleep 100 & echo $!; wait"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop("KILL", 0) })
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		if tl := p.Tail(1); len(tl) == 1 {
			pid, _ = strconv.Atoi(tl[0])
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 || !pidAlive(pid) {
		t.Fatalf("sleep child pid %d", pid)
	}
	if err := p.Stop("KILL", 0); err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid)
}

func TestStopGracefulVsIgnored(t *testing.T) {
	p := helper(t, "term", nil)
	waitLine(t, p, "ready")
	start := time.Now()
	if err := p.Stop("TERM", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if time.Since(start) > 4*time.Second {
			t.Fatal("graceful stop took the whole grace period")
		}
		if p.ExitErr() != nil {
			t.Fatalf("expected clean exit, got %v", p.ExitErr())
		}
		waitLine(t, p, "graceful")
	}

	if runtime.GOOS == "windows" {
		return
	}
	q := helper(t, "ignore", nil)
	waitLine(t, q, "ready")
	start = time.Now()
	if err := q.Stop("TERM", 300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	el := time.Since(start)
	if el < 250*time.Millisecond || el > 5*time.Second {
		t.Fatalf("kill after grace took %v", el)
	}
	if q.ExitErr() == nil {
		t.Fatal("expected kill error")
	}
	// Stop on an exited process is a no-op.
	if err := q.Stop("TERM", time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestWaitHealthy(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	p := helper(t, "sleep", nil)
	if err := WaitHealthy(context.Background(), p, srv.URL, 200, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if hits.Load() < 3 {
		t.Fatalf("hits %d", hits.Load())
	}

	// Timeout against an endpoint that never matches.
	err := WaitHealthy(context.Background(), p, srv.URL, 418, 600*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "not healthy") {
		t.Fatalf("timeout err %v", err)
	}
	// Context cancel.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitHealthy(ctx, nil, srv.URL, 418, time.Minute); err == nil {
		t.Fatal("expected ctx error")
	}
}

func TestWaitHealthyProcessExits(t *testing.T) {
	p := helper(t, "echo", map[string]string{"HELPER_CODE": "1"})
	// Nothing listens here (port from FreePort), so only the exit can end it.
	port, err := FreePort(nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = WaitHealthy(context.Background(), p, fmt.Sprintf("http://127.0.0.1:%d/health", port), 200, 30*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exited") || !strings.Contains(err.Error(), "out1") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("did not return early")
	}
}

func TestFreePort(t *testing.T) {
	lo, hi := 49152, 65535
	if runtime.GOOS == "linux" {
		lo, hi = 32768, 60999
	}
	seen := map[int]bool{}
	for i := 0; i < 50; i++ {
		port, err := FreePort(seen)
		if err != nil {
			t.Fatal(err)
		}
		if port < lo || port > hi {
			t.Fatalf("port %d outside %d-%d", port, lo, hi)
		}
		if seen[port] {
			t.Fatalf("excluded port %d returned", port)
		}
		seen[port] = true
	}
}

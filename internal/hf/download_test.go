package hf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestMain doubles as the fake `hf` CLI: when LLBOX_FAKE_HF is set the test
// binary behaves like `hf download` instead of running tests.
func TestMain(m *testing.M) {
	if mode := os.Getenv("LLBOX_FAKE_HF"); mode != "" {
		os.Exit(fakeHF(mode))
	}
	os.Exit(m.Run())
}

const fakeChunk = 1000

// fakeHF writes <local-dir>/<include>.incomplete under hf's cache layout in
// chunks, then renames it into place. Modes: "ok", "hang" (never finishes,
// exits on SIGTERM), "fail".
func fakeHF(mode string) int {
	args := os.Args[1:]
	var dest string
	var includes []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--local-dir" && i+1 < len(args):
			dest = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--include="):
			includes = append(includes, strings.TrimPrefix(args[i], "--include="))
		}
	}
	if dump := os.Getenv("LLBOX_FAKE_DUMP"); dump != "" {
		var b strings.Builder
		for _, a := range args {
			b.WriteString(a + "\n")
		}
		b.WriteString("--env--\n")
		for _, k := range []string{"HF_TOKEN", "HF_HUB_DISABLE_TELEMETRY", "HF_XET_HIGH_PERFORMANCE"} {
			fmt.Fprintf(&b, "%s=%s\n", k, os.Getenv(k))
		}
		_ = os.WriteFile(dump, []byte(b.String()), 0o644)
	}
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM, os.Interrupt)
	fmt.Println("fake hf starting")
	if mode == "fail" {
		fmt.Fprintln(os.Stderr, "401 Client Error: gated repo")
		return 3
	}
	for _, inc := range includes {
		inc2 := filepath.Join(dest, ".cache", "huggingface", "download", inc+".incomplete")
		_ = os.MkdirAll(filepath.Dir(inc2), 0o755)
		f, err := os.Create(inc2)
		if err != nil {
			return 4
		}
		for i := 0; i < 4; i++ {
			f.Write(make([]byte, fakeChunk))
			f.Sync()
			select {
			case <-term:
				return 0
			case <-time.After(80 * time.Millisecond):
			}
		}
		f.Close()
		if mode == "hang" {
			<-term
			return 0
		}
		final := filepath.Join(dest, inc)
		_ = os.MkdirAll(filepath.Dir(final), 0o755)
		if os.Rename(inc2, final) != nil {
			return 5
		}
	}
	return 0
}

func fakeSpec(t *testing.T, mode string, includes ...string) DownloadSpec {
	t.Helper()
	t.Setenv("LLBOX_FAKE_HF", mode)
	pollInterval = 30 * time.Millisecond
	return DownloadSpec{Repo: "unsloth/Qwen3-0.6B-GGUF", Dest: t.TempDir(), Include: includes, Expected: int64(len(includes)) * 4 * fakeChunk}
}

func TestDownloadArgv(t *testing.T) {
	s := DownloadSpec{Repo: "o/r", Revision: "v1", Dest: "/d", Include: []string{"a.gguf", "Q4/*.gguf", "-x"}, Token: "sekret", HighPerf: true}
	got := downloadArgv("/bin/hf", s)
	want := []string{"/bin/hf", "download", "o/r", "--local-dir", "/d", "--revision", "v1", "--include=a.gguf", "--include=Q4/*.gguf", "--include=-x"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %q", got)
	}
	for _, a := range got {
		if strings.Contains(a, "sekret") {
			t.Error("token leaked into argv")
		}
	}
	env := downloadEnv(s)
	if env["HF_TOKEN"] != "sekret" || env["HF_HUB_DISABLE_TELEMETRY"] != "1" || env["HF_XET_HIGH_PERFORMANCE"] != "1" {
		t.Errorf("env = %v", env)
	}
	env = downloadEnv(DownloadSpec{})
	if _, ok := env["HF_TOKEN"]; ok {
		t.Error("empty token must not be set")
	}
	if _, ok := env["HF_XET_HIGH_PERFORMANCE"]; ok {
		t.Error("high perf must be opt-in")
	}
	if got := downloadArgv("hf", DownloadSpec{Repo: "o/r", Dest: "/d", Include: []string{"a"}}); strings.Contains(strings.Join(got, " "), "--revision") {
		t.Error("revision should be omitted when empty")
	}
}

func TestValidate(t *testing.T) {
	ok := DownloadSpec{Repo: "o/r", Dest: filepath.Join(t.TempDir()), Include: []string{"a.gguf"}}
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*DownloadSpec){
		"repo":      func(s *DownloadSpec) { s.Repo = "--help" },
		"relative":  func(s *DownloadSpec) { s.Dest = "rel" },
		"noinclude": func(s *DownloadSpec) { s.Include = nil },
		"dotdot":    func(s *DownloadSpec) { s.Include = []string{"../x"} },
		"abs":       func(s *DownloadSpec) { s.Include = []string{"/etc/passwd"} },
		"emptyinc":  func(s *DownloadSpec) { s.Include = []string{""} },
		"revflag":   func(s *DownloadSpec) { s.Revision = "--token" },
	} {
		s := ok
		mut(&s)
		if err := s.validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestGlobMatch(t *testing.T) {
	for _, tc := range []struct {
		g, n string
		want bool
	}{
		{"*.gguf", "a.gguf", true},
		{"*.gguf", "d/a.gguf", true},
		{"Q4_K_M/*", "Q4_K_M/m-00001-of-00002.gguf", true},
		{"Q4_K_M/*", "Q8_0/m.gguf", false},
		{"*Q4_K_M*", "x-Q4_K_M.gguf", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"*", "", true},
		{"a*", "", false},
	} {
		if got := globMatch(tc.g, tc.n); got != tc.want {
			t.Errorf("globMatch(%q,%q) = %v", tc.g, tc.n, got)
		}
	}
}

func TestDownloadOK(t *testing.T) {
	spec := fakeSpec(t, "ok", "sub/a.gguf", "b.gguf")
	spec.Token, spec.HighPerf, spec.Revision = "tok123", true, "main"
	dump := filepath.Join(t.TempDir(), "dump")
	t.Setenv("LLBOX_FAKE_DUMP", dump)

	var mu sync.Mutex
	var prog []float64
	var logs []string
	err := Download(context.Background(), os.Args[0], spec,
		func(l string) { mu.Lock(); logs = append(logs, l); mu.Unlock() },
		func(f float64) { mu.Lock(); prog = append(prog, f); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prog) < 3 || prog[len(prog)-1] != 1 {
		t.Fatalf("progress = %v", prog)
	}
	mid := false
	for i, f := range prog {
		if f < 0 || f > 1 {
			t.Errorf("out of range %v", f)
		}
		if i > 0 && f < prog[i-1]-1e-9 && f != 1 {
			t.Errorf("progress went backwards: %v", prog)
		}
		if f > 0 && f < 0.999 {
			mid = true
		}
	}
	if !mid {
		t.Errorf("no intermediate progress: %v", prog)
	}
	found := false
	for _, l := range logs {
		found = found || strings.Contains(l, "fake hf starting")
	}
	if !found {
		t.Errorf("logs = %v", logs)
	}
	for _, p := range []string{"sub/a.gguf", "b.gguf"} {
		if st, err := os.Stat(filepath.Join(spec.Dest, p)); err != nil || st.Size() != 4*fakeChunk {
			t.Errorf("%s: %v", p, err)
		}
	}
	b, _ := os.ReadFile(dump)
	d := string(b)
	for _, want := range []string{"download\nunsloth/Qwen3-0.6B-GGUF\n--local-dir\n" + spec.Dest + "\n--revision\nmain\n--include=sub/a.gguf\n--include=b.gguf\n",
		"HF_TOKEN=tok123", "HF_HUB_DISABLE_TELEMETRY=1", "HF_XET_HIGH_PERFORMANCE=1"} {
		if !strings.Contains(d, want) {
			t.Errorf("dump lacks %q:\n%s", want, d)
		}
	}
	if strings.Contains(strings.Split(d, "--env--")[0], "tok123") {
		t.Error("token in argv")
	}
}

func TestDownloadGlobProgress(t *testing.T) {
	spec := fakeSpec(t, "ok", "Q4/a.gguf")
	spec.Include = []string{"Q4/*.gguf"}
	// Pre-existing matching file counts toward progress.
	os.MkdirAll(filepath.Join(spec.Dest, "Q4"), 0o755)
	os.WriteFile(filepath.Join(spec.Dest, "Q4", "x.gguf"), make([]byte, 10), 0o644)
	if got := bytesOnDisk(spec.Dest, spec.Include); got != 10 {
		t.Errorf("bytesOnDisk = %d", got)
	}
	os.MkdirAll(filepath.Join(spec.Dest, ".cache", "huggingface", "download", "Q4"), 0o755)
	os.WriteFile(filepath.Join(spec.Dest, ".cache", "huggingface", "download", "Q4", "y.gguf.incomplete"), make([]byte, 5), 0o644)
	os.WriteFile(filepath.Join(spec.Dest, ".cache", "huggingface", "download", "Q4", "y.gguf.metadata"), make([]byte, 99), 0o644)
	if got := bytesOnDisk(spec.Dest, spec.Include); got != 15 {
		t.Errorf("bytesOnDisk with incomplete = %d", got)
	}
}

func TestDownloadFail(t *testing.T) {
	spec := fakeSpec(t, "fail", "a.gguf")
	err := Download(context.Background(), os.Args[0], spec, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "gated repo") {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadCancel(t *testing.T) {
	spec := fakeSpec(t, "hang", "a.gguf")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- Download(ctx, os.Args[0], spec, nil, func(f float64) {
			if f > 0 {
				select {
				case started <- struct{}{}:
				default:
				}
			}
		})
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no progress")
	}
	t0 := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		if time.Since(t0) > 4*time.Second {
			t.Errorf("cancel took %v", time.Since(t0))
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancel did not return")
	}
	// Partial data stays for hf to resume.
	if _, err := os.Stat(filepath.Join(spec.Dest, ".cache", "huggingface", "download", "a.gguf.incomplete")); err != nil {
		t.Errorf("partial file missing: %v", err)
	}
}

func TestDownloadBadSpec(t *testing.T) {
	if err := Download(context.Background(), "hf", DownloadSpec{Repo: "bad"}, nil, nil); err == nil {
		t.Fatal("expected error")
	}
}

// ---- CLI discovery / install ----

func TestFindCLI(t *testing.T) {
	look := func(ok bool) func(string) (string, error) {
		return func(string) (string, error) {
			if ok {
				return "/usr/bin/hf", nil
			}
			return "", errors.New("nope")
		}
	}
	home := func() (string, error) { return "/home/u", nil }
	if p, ok := findCLI(look(true), home, func(string) bool { return false }); !ok || p != "/usr/bin/hf" {
		t.Errorf("PATH: %q %v", p, ok)
	}
	var probed string
	p, ok := findCLI(look(false), home, func(p string) bool { probed = p; return true })
	if !ok || p != probed || !strings.HasSuffix(filepath.ToSlash(p), ".local/bin/hf") && !strings.HasSuffix(filepath.ToSlash(p), ".local/bin/hf.exe") {
		t.Errorf("fallback: %q %v", p, ok)
	}
	if _, ok := findCLI(look(false), home, func(string) bool { return false }); ok {
		t.Error("should not be found")
	}
	if _, ok := findCLI(look(false), func() (string, error) { return "", errors.New("x") }, func(string) bool { return true }); ok {
		t.Error("no home, no PATH")
	}
}

func TestInstallCLI(t *testing.T) {
	both := func(n string) (string, error) { return "/bin/" + n, nil }
	onlyPy := func(n string) (string, error) {
		if strings.HasPrefix(n, "python") {
			return "/bin/" + n, nil
		}
		return "", errors.New("missing")
	}
	none := func(string) (string, error) { return "", errors.New("missing") }
	found := func() (string, bool) { return "/home/u/.local/bin/hf", true }
	notFound := func() (string, bool) { return "", false }

	var calls [][]string
	rec := func(failFirst int) runner {
		n := 0
		return func(_ context.Context, argv []string, logf func(string)) error {
			calls = append(calls, argv)
			n++
			if n <= failFirst {
				return errors.New("exit 1")
			}
			return nil
		}
	}
	var logs []string
	logf := func(s string) { logs = append(logs, s) }

	// uv present and works: only uv is run.
	calls = nil
	p, err := installCLI(context.Background(), logf, rec(0), both, found)
	if err != nil || p != "/home/u/.local/bin/hf" || len(calls) != 1 {
		t.Fatalf("uv ok: %q %v %v", p, err, calls)
	}
	wantUV := []string{"/bin/uv", "tool", "install", "--upgrade", "huggingface_hub[hf_xet]"}
	if !reflect.DeepEqual(calls[0], wantUV) {
		t.Errorf("uv argv = %q", calls[0])
	}
	// uv fails: pip fallback.
	calls = nil
	if _, err = installCLI(context.Background(), logf, rec(1), both, found); err != nil || len(calls) != 2 {
		t.Fatalf("fallback: %v %v", err, calls)
	}
	if got := calls[1][1:]; got[0] != "-m" || got[1] != "pip" || got[2] != "install" || got[3] != "--user" || got[len(got)-1] != "huggingface_hub[hf_xet]" {
		t.Errorf("pip argv = %q", calls[1])
	}
	// No uv: straight to pip.
	calls = nil
	if _, err = installCLI(context.Background(), logf, rec(0), onlyPy, found); err != nil || len(calls) != 1 || !strings.Contains(calls[0][0], "python") {
		t.Fatalf("pip only: %v %v", err, calls)
	}
	// Neither tool.
	if _, err = installCLI(context.Background(), logf, rec(0), none, found); err == nil || !strings.Contains(err.Error(), "uv") {
		t.Errorf("none: %v", err)
	}
	// Both fail.
	calls = nil
	if _, err = installCLI(context.Background(), logf, rec(2), both, found); err == nil || len(calls) != 2 {
		t.Errorf("both fail: %v", err)
	}
	// Installed but not locatable.
	if _, err = installCLI(context.Background(), logf, rec(0), onlyPy, notFound); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("not found: %v", err)
	}
	// Cancellation is surfaced, no fallback.
	ctx, cancel := context.WithCancel(context.Background())
	calls = nil
	_, err = installCLI(ctx, logf, func(_ context.Context, argv []string, _ func(string)) error {
		calls = append(calls, argv)
		cancel()
		return errors.New("killed")
	}, both, found)
	if !errors.Is(err, context.Canceled) || len(calls) != 1 {
		t.Errorf("cancel: %v %v", err, calls)
	}
	if len(logs) == 0 {
		t.Error("no log output")
	}
}

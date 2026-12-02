package installer

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/events"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/tasks"
)

const helpRecipe = `recipe: 1
id: fakehelp
name: Fake Help
version: "1"
kind: runner
binary: bin/engine
launch:
  run: ["${{ binary }}", --port, "${{ port }}"]
`

// newDiscoverEnv makes a service and an install row that is "ready" with a
// shell script standing in for the engine: it prints the llama-server help
// text from the params testdata and counts how often it ran.
func newDiscoverEnv(t *testing.T, recipeYAML string) (*Service, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in engine is a shell script")
	}
	dir := t.TempDir()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	b := events.NewBroker()
	tm, _ := tasks.NewManager(db, b, filepath.Join(dir, "logs"))
	cat, _ := catalog.Builtin()
	s := New(Deps{DB: db, Tasks: tm, Facts: detect.NewCache(detect.Options{DataDir: dir}), Catalog: cat, Events: b, Dir: filepath.Join(dir, "installs")})

	help, err := os.ReadFile(filepath.Join("..", "params", "testdata", "llama-server-help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(s.d.Dir, "eng")
	if err := os.MkdirAll(filepath.Join(inst, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(inst, "help.txt"), help, 0o644)
	script := filepath.Join(inst, "bin", "engine")
	writeEngine(t, script, "")
	now := store.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO installs(id, recipe_id, recipe_version, recipe_hash, recipe_source, recipe_yaml, kind, inputs, lock,
		status, dir, created_at, updated_at) VALUES('eng','fakehelp','1','h','import',?,'runner','{}',?,?,?,?,?)`,
		recipeYAML, `{"binary":"bin/engine"}`, StatusReady, inst, now, now); err != nil {
		t.Fatal(err)
	}
	return s, inst, script
}

// writeEngine writes the stand-in: it counts runs in "runs" next to it and
// prints help.txt (or fails when a file named "broken" exists).
func writeEngine(t *testing.T, path, extra string) {
	t.Helper()
	body := "#!/bin/sh\ncd \"$(dirname \"$0\")/..\"\necho x >> runs\n[ -e broken ] && exit 1\ncat help.txt\n" + extra
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runs(t *testing.T, inst string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(inst, "runs"))
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "x")
}

func TestDiscoverRunsHelpOncePerProgram(t *testing.T) {
	s, inst, script := newDiscoverEnv(t, helpRecipe+"params:\n  discover: [\"${{ binary }}\", --help]\n")
	ctx := context.Background()

	d, err := s.Discover(ctx, "eng", false)
	if err != nil {
		t.Fatal(err)
	}
	var ctxSize bool
	for _, p := range d.Params {
		if p.Key == "ctx-size" && p.Type == "int" && p.Discovered && p.Group == "Advanced" {
			ctxSize = true
			if len(p.Aliases) != 1 || p.Aliases[0] != "c" {
				t.Errorf("aliases: %v", p.Aliases)
			}
		}
	}
	if !ctxSize || len(d.Params) < 50 {
		t.Fatalf("found %d params, ctx-size=%v", len(d.Params), ctxSize)
	}
	if runs(t, inst) != 1 {
		t.Fatalf("ran %d times", runs(t, inst))
	}
	if got := s.DiscoveredParams(ctx, "eng"); len(got) != len(d.Params) {
		t.Fatalf("cached %d", len(got))
	}

	// Looking again, even after the file is touched, doesn't run it.
	if _, err := s.Discover(ctx, "eng", false); err != nil || runs(t, inst) != 1 {
		t.Fatalf("second look: %v, ran %d", err, runs(t, inst))
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(script, later, later)
	if _, err := s.Discover(ctx, "eng", false); err != nil || runs(t, inst) != 1 {
		t.Fatalf("touched: %v, ran %d", err, runs(t, inst))
	}

	// A different program (an update) is asked again; so is a forced look.
	writeEngine(t, script, "# rebuilt\n")
	if _, err := s.Discover(ctx, "eng", false); err != nil || runs(t, inst) != 2 {
		t.Fatalf("changed program: %v, ran %d", err, runs(t, inst))
	}
	if _, err := s.Discover(ctx, "eng", true); err != nil || runs(t, inst) != 3 {
		t.Fatalf("forced: %v, ran %d", err, runs(t, inst))
	}
}

func TestDiscoverFailureIsRememberedAndExplained(t *testing.T) {
	s, inst, _ := newDiscoverEnv(t, helpRecipe+"params:\n  discover: [\"${{ binary }}\", --help]\n")
	ctx := context.Background()
	os.WriteFile(filepath.Join(inst, "broken"), nil, 0o644)
	if _, err := s.Discover(ctx, "eng", false); err == nil {
		t.Fatal("a failing --help should be reported")
	}
	d, err := s.Discovered(ctx, "eng")
	if err != nil || d == nil || d.Error == "" || len(d.Params) != 0 {
		t.Fatalf("recorded: %+v %v", d, err)
	}
	// Not asked again on every look.
	if got, err := s.Discover(ctx, "eng", false); err != nil || got.Error == "" || runs(t, inst) != 1 {
		t.Fatalf("second look: %+v %v ran %d", got, err, runs(t, inst))
	}
	if got := s.DiscoveredParams(ctx, "eng"); len(got) != 0 {
		t.Fatalf("params from a failure: %d", len(got))
	}
}

func TestDiscoverOnlyWhereItApplies(t *testing.T) {
	// A runner with no catalog and no params.discover: nothing to ask.
	s, inst, _ := newDiscoverEnv(t, helpRecipe)
	if d, err := s.Discover(context.Background(), "eng", false); d != nil || err != nil || runs(t, inst) != 0 {
		t.Fatalf("not applicable: %+v %v ran %d", d, err, runs(t, inst))
	}
	// A runner with a params catalog gets "<program> --help" by default.
	s, inst, _ = newDiscoverEnv(t, helpRecipe+"params:\n  catalog: llama-server\n")
	if d, err := s.Discover(context.Background(), "eng", false); err != nil || d == nil || len(d.Params) == 0 || runs(t, inst) != 1 {
		t.Fatalf("default help: %+v %v ran %d", d, err, runs(t, inst))
	}
	// A service doesn't, unless the recipe says how.
	s, inst, _ = newDiscoverEnv(t, strings.Replace(helpRecipe, "kind: runner", "kind: service", 1)+"params:\n  catalog: llama-server\n")
	if d, err := s.Discover(context.Background(), "eng", false); d != nil || err != nil || runs(t, inst) != 0 {
		t.Fatalf("service: %+v %v ran %d", d, err, runs(t, inst))
	}
}

func TestDiscoverIsBoundedAndPlain(t *testing.T) {
	s, inst, script := newDiscoverEnv(t, helpRecipe+"params:\n  discover: [\"${{ binary }}\", --help]\n")
	// An engine that prints far too much is cut off, not buffered whole.
	writeEngine(t, script, "head -c 6000000 /dev/zero | tr '\\0' 'a'\n")
	d, err := s.Discover(context.Background(), "eng", false)
	if err != nil || len(d.Params) == 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if runs(t, inst) != 1 {
		t.Fatalf("ran %d", runs(t, inst))
	}
	var b cappedBuffer
	b.Write([]byte(strings.Repeat("a", discoverMaxOutput+10)))
	b.Write([]byte("more"))
	if len(b.String()) != discoverMaxOutput {
		t.Fatalf("kept %d", len(b.String()))
	}
	// Proxy settings and credentials of llbox's own environment aren't passed on.
	t.Setenv("HTTPS_PROXY", "http://example.invalid:3128")
	t.Setenv("HF_TOKEN", "secret")
	env := strings.Join(helpEnv(map[string]string{"X": "1"}), "\n")
	for _, bad := range []string{"HTTPS_PROXY", "HF_TOKEN", "secret"} {
		if strings.Contains(env, bad) {
			t.Errorf("%s leaked into the environment", bad)
		}
	}
	for _, want := range []string{"X=1", "HF_HUB_OFFLINE=1"} {
		if !strings.Contains(env, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// A program that hangs is killed together with what it started, so nothing
// keeps the output open or lingers.
func TestHelpTimeoutKillsTheTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	old := discoverTimeout
	discoverTimeout = 500 * time.Millisecond
	defer func() { discoverTimeout = old }()
	dir := t.TempDir()
	pidf := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "e.sh")
	os.WriteFile(script, []byte("#!/bin/sh\nsleep 60 &\necho $! > "+pidf+"\nwait\n"), 0o755)
	start := time.Now()
	_, err := runHelp(context.Background(), dir, []string{script}, nil)
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
	b, _ := os.ReadFile(pidf)
	pid := strings.TrimSpace(string(b))
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat("/proc/" + pid); err == nil && runtime.GOOS == "linux" {
		st, _ := os.ReadFile("/proc/" + pid + "/stat")
		if !strings.Contains(string(st), ") Z") {
			t.Fatalf("child %s still running", pid)
		}
	}
}

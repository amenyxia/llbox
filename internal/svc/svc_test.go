package svc

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kardianos/service"

	"github.com/amenyxia/llbox/internal/paths"
)

func TestEffectiveScopeAndPrivilege(t *testing.T) {
	tests := []struct {
		goos  string
		in    paths.Scope
		want  paths.Scope
		needs bool
	}{
		{"linux", paths.User, paths.User, false},
		{"linux", paths.System, paths.System, true},
		{"darwin", paths.User, paths.User, false},
		{"darwin", paths.System, paths.System, true},
		{"windows", paths.User, paths.System, true},
		{"windows", paths.System, paths.System, true},
	}
	for _, tc := range tests {
		if got := effectiveScope(tc.goos, tc.in); got != tc.want {
			t.Errorf("%s/%v effectiveScope=%v want %v", tc.goos, tc.in, got, tc.want)
		}
		if got := needsPrivilege(tc.goos, tc.in); got != tc.needs {
			t.Errorf("%s/%v needsPrivilege=%v want %v", tc.goos, tc.in, got, tc.needs)
		}
	}
}

func TestBuildConfig(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		scope    paths.Scope
		userSvc  bool
		userName string
		opts     map[string]any
	}{
		{"linux user", "linux", paths.User, true, "", map[string]any{"Restart": "on-failure"}},
		{"linux system", "linux", paths.System, false, "alice", map[string]any{"Restart": "on-failure"}},
		{"darwin user", "darwin", paths.User, true, "", map[string]any{"RunAtLoad": true, "KeepAlive": true}},
		{"darwin system", "darwin", paths.System, false, "alice", map[string]any{"RunAtLoad": true}},
		{"windows user->system", "windows", paths.User, false, "", map[string]any{"OnFailure": "restart"}},
		{"windows system", "windows", paths.System, false, "", map[string]any{"OnFailure": "restart"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runAs := ""
			if tc.scope == paths.System && tc.goos != "windows" {
				runAs = "alice"
			}
			c := buildConfig(tc.goos, tc.scope, "/bin/llbox", "/data", runAs)
			if c.Name != "llbox" || c.Executable != "/bin/llbox" {
				t.Fatalf("bad name/exe: %+v", c)
			}
			want := []string{"serve", "--data-dir", "/data"}
			if len(c.Arguments) != 3 || c.Arguments[0] != want[0] || c.Arguments[1] != want[1] || c.Arguments[2] != want[2] {
				t.Fatalf("args %v", c.Arguments)
			}
			if got := c.Option["UserService"]; got != tc.userSvc {
				t.Errorf("UserService=%v want %v", got, tc.userSvc)
			}
			if c.UserName != tc.userName {
				t.Errorf("UserName=%q want %q", c.UserName, tc.userName)
			}
			for k, v := range tc.opts {
				if c.Option[k] != v {
					t.Errorf("option %s=%v want %v", k, c.Option[k], v)
				}
			}
			if tc.goos == "linux" {
				script, _ := c.Option["SystemdScript"].(string)
				wantTarget := "WantedBy=multi-user.target"
				if tc.scope == paths.User {
					wantTarget = "WantedBy=default.target"
				}
				if !strings.Contains(script, wantTarget) {
					t.Errorf("SystemdScript missing %q:\n%s", wantTarget, script)
				}
				if !strings.Contains(script, "RestartSec=5") {
					t.Errorf("SystemdScript missing RestartSec=5:\n%s", script)
				}
			}
		})
	}
}

func TestAtomicCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "bin", "llbox")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"v1", "version-two-longer"} {
		if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := atomicCopy(src, dst); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(dst)
		if string(b) != content {
			t.Fatalf("got %q want %q", b, content)
		}
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(dst)
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("mode %v", fi.Mode())
		}
	}
	ents, _ := os.ReadDir(filepath.Dir(dst))
	if len(ents) != 1 {
		t.Fatalf("temp files left behind: %v", ents)
	}
	if err := atomicCopy(filepath.Join(dir, "missing"), dst); err == nil {
		t.Fatal("expected error for missing src")
	}
}

func TestSafeToPurge(t *testing.T) {
	h, _ := os.UserHomeDir()
	for _, bad := range []string{"", string(filepath.Separator), h} {
		if safeToPurge(bad) == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	if err := safeToPurge(filepath.Join(h, ".local", "share", "llbox")); err != nil {
		t.Error(err)
	}
}

// fakeCtl records calls and can inject failures.
type fakeCtl struct {
	calls     []string
	status    service.Status
	statusErr error
	failOn    string
}

func (f *fakeCtl) do(n string) error {
	f.calls = append(f.calls, n)
	if f.failOn == n {
		return errors.New("boom " + n)
	}
	return nil
}
func (f *fakeCtl) Install() error   { return f.do("install") }
func (f *fakeCtl) Uninstall() error { return f.do("uninstall") }
func (f *fakeCtl) Start() error     { return f.do("start") }
func (f *fakeCtl) Stop() error      { return f.do("stop") }
func (f *fakeCtl) Status() (service.Status, error) {
	return f.status, f.statusErr
}

type fixture struct {
	e              *env
	ctl            *fakeCtl
	root, exe, bin string
	data           string
	runAs          string
	chowned        string // user the data dir was chowned to
	priv           bool
	cfg            *service.Config
}

func newFixture(t *testing.T, goos string) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		root: root,
		exe:  filepath.Join(root, "src", "llbox"),
		bin:  filepath.Join(root, "inst", "bin", "llbox"),
		data: filepath.Join(root, "data"),
		priv: true,
		ctl:  &fakeCtl{statusErr: service.ErrNotInstalled},
	}
	if err := os.MkdirAll(filepath.Dir(f.exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.e = &env{
		goos:         goos,
		executable:   func() (string, error) { return f.exe, nil },
		isPrivileged: func() bool { return f.priv },
		manager:      func() string { return "fake" },
		binaryPath:   func(paths.Scope) string { return f.bin },
		dataDir:      func(paths.Scope) string { return f.data },
		newCtl:       func(c *service.Config) (serviceCtl, error) { f.cfg = c; return f.ctl, nil },
		copyBinary:   atomicCopy,
		runAsUser: func(runAs string) (string, error) {
			if runAs == "" {
				runAs = "alice" // stands in for $SUDO_USER
			}
			f.runAs = runAs
			return runAs, nil
		},
		chownTree:  func(_, user string) error { f.chowned = user; return nil },
		secureDir:  func(d string) error { return os.Chmod(d, 0o700) },
		guiSession: func() bool { return true },
	}
	return f
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestInstallSuccessLinuxSystem(t *testing.T) {
	f := newFixture(t, "linux")
	res, err := install(f.e, InstallOptions{Scope: paths.System})
	if err != nil {
		t.Fatal(err)
	}
	if res.BinaryPath != f.bin || res.DataDir != f.data || res.ServiceName != "llbox" || res.Manager != "fake" {
		t.Fatalf("%+v", res)
	}
	if !exists(f.bin) || !exists(f.data) || f.chowned != "alice" || f.cfg.UserName != "alice" {
		t.Fatal("missing side effects")
	}
	if got := f.ctl.calls; len(got) != 2 || got[0] != "install" || got[1] != "start" {
		t.Fatalf("calls %v", got)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(f.data)
		if fi.Mode().Perm() != 0o700 {
			t.Fatalf("data dir mode %v", fi.Mode())
		}
	}
}

func TestInstallHereKeepsBinary(t *testing.T) {
	f := newFixture(t, "linux")
	res, err := install(f.e, InstallOptions{Scope: paths.User, Here: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.BinaryPath != f.exe || exists(f.bin) {
		t.Fatalf("Here must not copy: %+v", res)
	}
	if f.chowned != "" {
		t.Fatal("user scope must not create system user")
	}
}

func TestInstallNotPrivileged(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		f := newFixture(t, goos)
		f.priv = false
		if _, err := install(f.e, InstallOptions{Scope: paths.System}); err == nil {
			t.Fatalf("%s: expected privilege error", goos)
		}
		if exists(f.bin) || exists(f.data) || len(f.ctl.calls) != 0 {
			t.Fatalf("%s: side effects before privilege check", goos)
		}
	}
	// User scope on linux needs no privilege.
	f := newFixture(t, "linux")
	f.priv = false
	if _, err := install(f.e, InstallOptions{Scope: paths.User}); err != nil {
		t.Fatal(err)
	}
}

func TestInstallAlreadyInstalled(t *testing.T) {
	f := newFixture(t, "linux")
	f.ctl.statusErr = nil
	f.ctl.status = service.StatusStopped
	_, err := install(f.e, InstallOptions{Scope: paths.System})
	if !errors.Is(err, ErrAlreadyInstalled) {
		t.Fatalf("got %v", err)
	}
	if exists(f.bin) || exists(f.data) {
		t.Fatal("must not touch disk")
	}
}

func TestInstallStatusUnknownError(t *testing.T) {
	f := newFixture(t, "linux")
	f.ctl.statusErr = errors.New("dbus down")
	if _, err := install(f.e, InstallOptions{Scope: paths.System}); err == nil || errors.Is(err, ErrAlreadyInstalled) {
		t.Fatalf("got %v", err)
	}
}

func TestInstallRollback(t *testing.T) {
	for _, failOn := range []string{"install", "start"} {
		t.Run(failOn, func(t *testing.T) {
			f := newFixture(t, "linux")
			f.ctl.failOn = failOn
			if _, err := install(f.e, InstallOptions{Scope: paths.System}); err == nil {
				t.Fatal("expected error")
			}
			if exists(f.bin) {
				t.Error("binary not rolled back")
			}
			if exists(f.data) {
				t.Error("data dir not rolled back")
			}
			last := f.ctl.calls[len(f.ctl.calls)-1]
			if failOn == "start" && last != "uninstall" {
				t.Errorf("service not unregistered: %v", f.ctl.calls)
			}
		})
	}
}

func TestInstallRollbackKeepsPreexisting(t *testing.T) {
	f := newFixture(t, "linux")
	if err := os.MkdirAll(f.data, 0o755); err != nil {
		t.Fatal(err)
	}
	f.ctl.failOn = "install"
	if _, err := install(f.e, InstallOptions{Scope: paths.System}); err == nil {
		t.Fatal("expected error")
	}
	if !exists(f.data) {
		t.Error("pre-existing data dir was deleted")
	}
}

func TestInstallCopyFailureRollsBack(t *testing.T) {
	f := newFixture(t, "linux")
	f.e.copyBinary = func(string, string) error { return errors.New("disk full") }
	if _, err := install(f.e, InstallOptions{Scope: paths.System}); err == nil {
		t.Fatal("expected error")
	}
	if exists(f.data) || len(f.ctl.calls) != 0 {
		t.Fatal("later steps ran")
	}
}

func TestUninstall(t *testing.T) {
	f := newFixture(t, "linux")
	if _, err := install(f.e, InstallOptions{Scope: paths.System}); err != nil {
		t.Fatal(err)
	}
	f.ctl.statusErr = nil
	f.ctl.status = service.StatusRunning
	f.ctl.calls = nil
	if err := uninstall(f.e, UninstallOptions{Scope: paths.System, Purge: true}); err != nil {
		t.Fatal(err)
	}
	if exists(f.bin) || exists(f.data) {
		t.Fatal("binary/data not removed")
	}
	if got := f.ctl.calls; len(got) != 2 || got[0] != "stop" || got[1] != "uninstall" {
		t.Fatalf("calls %v", got)
	}
}

func TestUninstallKeepsRunningBinaryAndData(t *testing.T) {
	f := newFixture(t, "linux")
	f.ctl.statusErr = nil
	f.ctl.status = service.StatusRunning
	// The running executable IS the installed binary.
	f.bin = f.exe
	os.MkdirAll(f.data, 0o700)
	err := uninstall(f.e, UninstallOptions{Scope: paths.System})
	if !errors.Is(err, ErrBinaryKept) {
		t.Fatalf("got %v", err)
	}
	if !exists(f.exe) || !exists(f.data) {
		t.Fatal("binary and data must be kept")
	}
	if f.ctl.calls[len(f.ctl.calls)-1] != "uninstall" {
		t.Fatalf("service must still be removed: %v", f.ctl.calls)
	}
}

func TestUninstallNotPrivileged(t *testing.T) {
	f := newFixture(t, "windows")
	f.priv = false
	if err := uninstall(f.e, UninstallOptions{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestQueryStatus(t *testing.T) {
	f := newFixture(t, "linux")
	st, err := queryStatus(f.e, paths.User)
	if err != nil || st.Installed || st.Running || st.Manager != "fake" {
		t.Fatalf("%+v %v", st, err)
	}
	f.ctl.statusErr, f.ctl.status = nil, service.StatusRunning
	if st, _ = queryStatus(f.e, paths.User); !st.Installed || !st.Running {
		t.Fatalf("%+v", st)
	}
	f.ctl.status = service.StatusStopped
	if st, _ = queryStatus(f.e, paths.User); !st.Installed || st.Running {
		t.Fatalf("%+v", st)
	}
	f.ctl.statusErr = errors.New("x")
	if _, err = queryStatus(f.e, paths.User); err == nil {
		t.Fatal("expected error")
	}
}

func TestRunnerStopOnce(t *testing.T) {
	starts, stops := 0, 0
	r := &runner{p: Program{
		Start: func() error { starts++; return nil },
		Stop:  func() error { stops++; return nil },
	}}
	_ = r.Start(nil)
	_ = r.Stop(nil)
	_ = r.Stop(nil)
	if starts != 1 || stops != 1 {
		t.Fatalf("starts=%d stops=%d", starts, stops)
	}
	r2 := &runner{}
	if r2.Start(nil) != nil || r2.Stop(nil) != nil {
		t.Fatal("nil funcs must be fine")
	}
}

func TestInstallHereRejectedForSystem(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		f := newFixture(t, goos)
		if _, err := install(f.e, InstallOptions{Scope: paths.System, Here: true}); err == nil {
			t.Errorf("%s: --here with system scope must be rejected", goos)
		}
		if len(f.ctl.calls) != 0 {
			t.Errorf("%s: service touched: %v", goos, f.ctl.calls)
		}
	}
}

// A mistyped --data-dir pointing at an unrelated non-empty directory must
// never be chowned (install) or deleted (uninstall --purge).
func TestForeignDataDirRefused(t *testing.T) {
	f := newFixture(t, "linux")
	foreign := filepath.Join(f.root, "usr")
	os.MkdirAll(foreign, 0o755)
	os.WriteFile(filepath.Join(foreign, "important"), []byte("x"), 0o644)

	if _, err := install(f.e, InstallOptions{Scope: paths.System, DataDir: foreign}); err == nil || f.chowned != "" {
		t.Fatalf("install into foreign dir: err=%v chowned=%v", err, f.chowned)
	}
	f.ctl.statusErr = nil // pretend installed
	if err := uninstall(f.e, UninstallOptions{Scope: paths.System, Purge: true, DataDir: foreign}); err == nil {
		t.Fatal("purge of foreign dir must fail")
	}
	if !exists(filepath.Join(foreign, "important")) {
		t.Fatal("foreign dir was deleted")
	}
	// A real data dir (has llbox.db) is accepted.
	os.WriteFile(filepath.Join(foreign, "llbox.db"), nil, 0o600)
	if err := uninstall(f.e, UninstallOptions{Scope: paths.System, Purge: true, DataDir: foreign}); err != nil {
		t.Fatalf("purge real data dir: %v", err)
	}
}

func TestInstallSystemRunAs(t *testing.T) {
	f := newFixture(t, "linux")
	if _, err := install(f.e, InstallOptions{Scope: paths.System, RunAs: "alice"}); err != nil {
		t.Fatal(err)
	}
	if f.cfg.UserName != "alice" || f.chowned != "alice" {
		t.Fatalf("UserName=%q chowned=%q, want alice", f.cfg.UserName, f.chowned)
	}
	// Windows ignores it (LocalSystem) and never asks for a user.
	w := newFixture(t, "windows")
	w.e.runAsUser = func(string) (string, error) { t.Fatal("runAsUser called on windows"); return "", nil }
	if _, err := install(w.e, InstallOptions{Scope: paths.System}); err != nil {
		t.Fatal(err)
	}
	if w.cfg.UserName != "" {
		t.Fatalf("windows UserName=%q", w.cfg.UserName)
	}
}

// On a Mac reached over ssh with nobody at the screen there is no session for
// a per-user service: say so before touching anything. The machine-wide one
// doesn't need it.
func TestInstallMacNeedsALogin(t *testing.T) {
	f := newFixture(t, "darwin")
	f.e.guiSession = func() bool { return false }
	if _, err := install(f.e, InstallOptions{Scope: paths.User}); err == nil || len(f.ctl.calls) != 0 || exists(f.bin) {
		t.Fatalf("err %v, calls %v", err, f.ctl.calls)
	}
	res, err := install(f.e, InstallOptions{Scope: paths.System, RunAs: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	// launchd opens these as alice, who can't write to /var/log.
	logs := filepath.Join(res.DataDir, "logs")
	if f.cfg.Option["LogDirectory"] != logs || !exists(logs) {
		t.Fatalf("LogDirectory %v", f.cfg.Option["LogDirectory"])
	}
}

func TestInstallSystemNeedsRunAs(t *testing.T) {
	f := newFixture(t, "linux")
	f.e.runAsUser = func(string) (string, error) { return "", errors.New("no SUDO_USER") }
	if _, err := install(f.e, InstallOptions{Scope: paths.System}); err == nil {
		t.Fatal("expected error without a run-as user")
	}
	if len(f.ctl.calls) != 0 || exists(f.bin) {
		t.Fatal("must fail before touching anything")
	}
}

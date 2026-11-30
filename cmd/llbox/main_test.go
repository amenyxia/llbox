package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/store"
)

const goodPW = "correct horse battery"

var codeRE = regexp.MustCompile(`\b[0-9A-Z]{4}(?:-[0-9A-Z]{4}){3}\b`)

// exec runs the CLI in-process and captures both streams.
func exec(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// withStdin replaces os.Stdin with a pipe holding content.
func withStdin(t *testing.T, content string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(content); err != nil {
		t.Fatal(err)
	}
	w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; r.Close() })
}

// newDataDir creates a data dir whose database has the built-in roles.
func newDataDir(t *testing.T) (dir string, svc *auth.Service) {
	t.Helper()
	dir = t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "llbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc = auth.New(db, auth.Options{})
	if err := svc.EnsureBuiltinRoles(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return dir, svc
}

func TestVersion(t *testing.T) {
	code, out, errOut := exec("version")
	if code != 0 || errOut != "" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	for _, want := range []string{"llbox " + version, runtime.GOOS + "/" + runtime.GOARCH, runtime.Version()} {
		if !strings.Contains(out, want) {
			t.Errorf("version output %q lacks %q", out, want)
		}
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	code, out, _ := exec("help")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, c := range commands() {
		if !strings.Contains(out, c.name) || !strings.Contains(out, c.summary) {
			t.Errorf("usage lacks %q", c.name)
		}
	}
}

func TestDashHelpPrintsUsage(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		code, out, errOut := exec(flag)
		if code != 0 || !strings.Contains(out, "Usage: llbox <command>") {
			t.Errorf("`llbox %s` -> code %d, stdout %q, stderr %q; want the command list and exit 0", flag, code, out, errOut)
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	code, out, errOut := exec("frobnicate")
	if code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	if out != "" || !strings.Contains(errOut, `unknown command "frobnicate"`) || !strings.Contains(errOut, "Usage:") {
		t.Errorf("stdout %q stderr %q", out, errOut)
	}
}

func TestSubcommandHelpAndBadFlagsDoNotRunAnything(t *testing.T) {
	// -h and unknown flags must exit 2 before touching the node, services or disk.
	for _, args := range [][]string{
		{"serve", "-h"}, {"serve", "--bogus"},
		{"install", "-h"}, {"install", "--bogus"},
		{"uninstall", "-h"}, {"uninstall", "--bogus"},
		{"doctor", "--bogus"}, {"setup-code", "--bogus"}, {"reset-password", "--bogus"},
	} {
		code, _, errOut := exec(args...)
		if code != 2 {
			t.Errorf("%v: code %d, want 2 (stderr %q)", args, code, errOut)
		}
		if errOut == "" {
			t.Errorf("%v: no diagnostics on stderr", args)
		}
	}
}

func TestPickScope(t *testing.T) {
	type tc struct {
		user, system bool
		want         paths.Scope
		wantErr      string
	}
	var tests []tc
	if runtime.GOOS == "windows" {
		tests = []tc{
			{false, false, paths.System, ""},
			{false, true, paths.System, ""},
			{true, false, 0, "machine-wide"},
			{true, true, 0, "either"},
		}
	} else {
		tests = []tc{
			{false, false, paths.User, ""},
			{true, false, paths.User, ""},
			{false, true, paths.System, ""},
			{true, true, 0, "either"},
		}
	}
	for _, c := range tests {
		t.Run(fmt.Sprintf("user=%v,system=%v", c.user, c.system), func(t *testing.T) {
			got, err := pickScope(c.user, c.system)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

func TestUninstallScopeExplicitFlags(t *testing.T) {
	// With an explicit flag the answer is pure; without one it consults the
	// service manager, which these tests deliberately never touch.
	if _, err := uninstallScope(true, true); err == nil {
		t.Error("--user --system should be rejected")
	}
	if runtime.GOOS != "windows" {
		if s, err := uninstallScope(true, false); err != nil || s != paths.User {
			t.Errorf("--user: %v %v", s, err)
		}
		if s, err := uninstallScope(false, true); err != nil || s != paths.System {
			t.Errorf("--system: %v %v", s, err)
		}
	}
}

func TestInstallAndUninstallRejectConflictingScopeFlags(t *testing.T) {
	code, _, errOut := exec("install", "--user", "--system")
	if code != 2 || !strings.Contains(errOut, "either --user or --system") {
		t.Errorf("install: %d %q", code, errOut)
	}
	code, _, errOut = exec("uninstall", "--user", "--system")
	if code != 2 || !strings.Contains(errOut, "either --user or --system") {
		t.Errorf("uninstall: %d %q", code, errOut)
	}
}

func TestUninstallPurgeAbortsWithoutConfirmation(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"n\n", "\n", "", "maybe\n"} {
		withStdin(t, answer)
		code, out, _ := exec("uninstall", "--user", "--purge", "--data-dir", dir)
		if code != 1 || !strings.Contains(out, "Aborted") || !strings.Contains(out, dir) {
			t.Errorf("answer %q: code %d out %q", answer, code, out)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("data deleted despite refusal: %v", err)
		}
	}
}

func TestResolveDataDir(t *testing.T) {
	if got := resolveDataDir("/explicit/dir"); got != "/explicit/dir" {
		t.Errorf("flag: %q", got)
	}
	t.Setenv("LLBOX_DATA_DIR", "/from/env")
	if got := resolveDataDir(""); got != "/from/env" {
		t.Errorf("env: %q", got)
	}
	if got := resolveDataDir("/explicit/dir"); got != "/explicit/dir" {
		t.Errorf("flag must beat env: %q", got)
	}
	t.Setenv("LLBOX_DATA_DIR", "")
	if runtime.GOOS == "linux" {
		xdg := t.TempDir()
		t.Setenv("XDG_DATA_HOME", xdg)
		if err := os.MkdirAll(filepath.Join(xdg, "llbox"), 0o700); err != nil {
			t.Fatal(err)
		}
		// An existing per-user dir always wins over the system one.
		if got := resolveDataDir(""); got != filepath.Join(xdg, "llbox") {
			t.Errorf("user dir: %q", got)
		}
	}
}

func TestSetupCode(t *testing.T) {
	dir, svc := newDataDir(t)

	code, out, errOut := exec("setup-code", "--data-dir", dir)
	if code != 0 || errOut != "" {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	first := codeRE.FindString(out)
	if first == "" || !strings.Contains(out, "valid 24h") {
		t.Fatalf("stdout %q", out)
	}
	// A new code replaces the old one.
	_, out2, _ := exec("setup-code", "--data-dir", dir)
	second := codeRE.FindString(out2)
	if second == "" || second == first {
		t.Fatalf("second code %q vs first %q", second, first)
	}
	ctx := context.Background()
	if _, err := svc.CompleteSetup(ctx, first, "root", goodPW); err == nil {
		t.Error("replaced code still works")
	}
	if _, err := svc.CompleteSetup(ctx, second, "root", goodPW); err != nil {
		t.Errorf("issued code rejected: %v", err)
	}

	// Setup done: refuses and points at reset-password.
	code, out, errOut = exec("setup-code", "--data-dir", dir)
	if code != 1 || out != "" || !strings.Contains(errOut, "already complete") || !strings.Contains(errOut, "reset-password") {
		t.Errorf("after setup: %d %q %q", code, out, errOut)
	}
}

func TestSetupCodeWithoutDatabase(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := exec("setup-code", "--data-dir", dir)
	if code != 1 || !strings.Contains(errOut, "no database") {
		t.Errorf("%d %q", code, errOut)
	}
	// It must not create a database as a side effect.
	if _, err := os.Stat(filepath.Join(dir, "llbox.db")); !os.IsNotExist(err) {
		t.Errorf("database created: %v", err)
	}
}

func TestSetupCodeHonoursEnvDataDir(t *testing.T) {
	dir, _ := newDataDir(t)
	t.Setenv("LLBOX_DATA_DIR", dir)
	code, out, _ := exec("setup-code")
	if code != 0 || codeRE.FindString(out) == "" {
		t.Errorf("%d %q", code, out)
	}
}

func TestResetPassword(t *testing.T) {
	dir, svc := newDataDir(t)
	ctx := context.Background()
	acc, err := svc.CreateAccount(ctx, "Alice", goodPW, "owner")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.CreateSession(ctx, acc.ID, "127.0.0.1", "ua")
	if err != nil {
		t.Fatal(err)
	}
	const newPW = "a freshly reset passphrase"

	// Missing username argument.
	code, _, errOut := exec("reset-password", "--data-dir", dir)
	if code != 2 || !strings.Contains(errOut, "usage:") {
		t.Errorf("no username: %d %q", code, errOut)
	}
	code, _, _ = exec("reset-password", "--data-dir", dir, "a", "b")
	if code != 2 {
		t.Errorf("two usernames: %d", code)
	}

	// Unknown user.
	withStdin(t, newPW+"\n")
	code, _, errOut = exec("reset-password", "--data-dir", dir, "--password-stdin", "nobody")
	if code != 1 || !strings.Contains(errOut, `no account named "nobody"`) {
		t.Errorf("unknown user: %d %q", code, errOut)
	}

	// Weak password is refused and changes nothing.
	withStdin(t, "short\n")
	code, _, errOut = exec("reset-password", "--data-dir", dir, "--password-stdin", "alice")
	if code != 1 || !strings.Contains(errOut, "password") {
		t.Errorf("weak: %d %q", code, errOut)
	}
	if _, err := svc.Authenticate(ctx, "Alice", goodPW, "10.0.0.1"); err != nil {
		t.Errorf("old password broke after a refused reset: %v", err)
	}

	// Empty stdin.
	withStdin(t, "")
	code, _, errOut = exec("reset-password", "--data-dir", dir, "--password-stdin", "alice")
	if code != 1 {
		t.Errorf("empty stdin: %d %q", code, errOut)
	}

	// Success: username match is case-insensitive, CRLF is trimmed, the
	// password never appears in output, and sessions are revoked.
	withStdin(t, newPW+"\r\n")
	code, out, errOut := exec("reset-password", "--data-dir", dir, "--password-stdin", "ALICE")
	if code != 0 || errOut != "" {
		t.Fatalf("reset: %d %q %q", code, out, errOut)
	}
	if !strings.Contains(out, "Password for Alice reset") || strings.Contains(out+errOut, newPW) {
		t.Errorf("stdout = %q", out)
	}
	if _, err := svc.Authenticate(ctx, "Alice", newPW, "10.0.0.2"); err != nil {
		t.Errorf("new password rejected: %v", err)
	}
	if _, err := svc.Authenticate(ctx, "Alice", goodPW, "10.0.0.3"); err == nil {
		t.Error("old password still valid")
	}
	if ss, err := svc.ListSessions(ctx, acc.ID); err != nil || len(ss) != 0 {
		t.Errorf("sessions after reset: %v %v", ss, err)
	}

	// Without --password-stdin a non-terminal stdin is still read as a line.
	withStdin(t, goodPW+"\n")
	if code, _, errOut := exec("reset-password", "--data-dir", dir, "alice"); code != 0 {
		t.Errorf("piped stdin without flag: %d %q", code, errOut)
	}
	if _, err := svc.Authenticate(ctx, "Alice", goodPW, "10.0.0.4"); err != nil {
		t.Errorf("password from piped stdin not applied: %v", err)
	}
}

func TestResetPasswordWithoutDatabase(t *testing.T) {
	withStdin(t, goodPW+"\n")
	code, _, errOut := exec("reset-password", "--data-dir", t.TempDir(), "--password-stdin", "alice")
	if code != 1 || !strings.Contains(errOut, "no database") {
		t.Errorf("%d %q", code, errOut)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestDoctorCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("node: {name: t}\nlisten: {llbox: %q, gateway: %q}\n", freeAddr(t), freeAddr(t))
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := exec("doctor", "--data-dir", dir)
	if code != 0 || errOut != "" {
		t.Fatalf("code %d stderr %q out %s", code, errOut, out)
	}
	for _, want := range []string{"data dir", "config", "exposure", "loopback"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// A broken config is a failure exit.
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bogus: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = exec("doctor", "--data-dir", dir)
	if code != 1 || !strings.Contains(out, "FAIL") {
		t.Errorf("bad config: %d\n%s", code, out)
	}
}

func TestDoctorFixTightensPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("node: {name: t}\nlisten: {llbox: %q, gateway: %q}\n", freeAddr(t), freeAddr(t))
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := exec("doctor", "--data-dir", dir)
	if code != 0 || !strings.Contains(out, "WARN") || strings.Contains(out, "(fixed)") {
		t.Errorf("without --fix: %d\n%s", code, out)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 {
		t.Errorf("mode changed without --fix: %o", st.Mode().Perm())
	}
	code, out, _ = exec("doctor", "--data-dir", dir, "--fix")
	if code != 0 || !strings.Contains(out, "(fixed)") {
		t.Errorf("with --fix: %d\n%s", code, out)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("mode = %o, want 700", st.Mode().Perm())
	}
}

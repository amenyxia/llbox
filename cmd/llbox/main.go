// Command llbox runs and manages an llbox node.
//
//	llbox [serve]        run the node (default when no command is given)
//	llbox install        install as a background service
//	llbox uninstall      remove the service (optionally all data)
//	llbox doctor         check this node's health and exposure
//	llbox setup-code     print a fresh first-run setup code
//	llbox reset-password reset an account's password (local recovery)
//	llbox version        print the version
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/doctor"
	"github.com/amenyxia/llbox/internal/node"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/svc"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type command struct {
	name    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}

func commands() []command {
	return []command{
		{"serve", "run the node (default)", cmdServe},
		{"install", "install llbox as a background service", cmdInstall},
		{"uninstall", "remove the llbox service", cmdUninstall},
		{"doctor", "check this node's health and exposure", cmdDoctor},
		{"init", "set this computer up: name, address for other computers, web access", cmdInit},
		{"status", "show this node, linked computers, loaded models and tasks", cmdStatus},
		{"hotswap", "reload the llbox binary in-place without dropping running models", cmdHotswap},
		{"join", "set this machine up from a code and link it (a computer of yours, or a worker): join <code>", cmdJoin},
		{"link", "link computers: invite | replace <computer> | join <code> | list | remove <computer>", cmdLink},
		{"addresses", "show or set the addresses other computers use to reach this one: set <address>... | clear", cmdAddresses},
		{"features", "show or turn optional features on or off: features [<name> on|off]", cmdFeatures},
		{"cost", "set what a computer costs per hour: cost <computer> <amount>/h | --watts N --kwh P", cmdCost},
		{"ui", "show or set web access: on | local | off", cmdUI},
		{"setup-code", "print a fresh first-run setup code", cmdSetupCode},
		{"mcp", "serve MCP over stdio for desktop AI clients (uses $LLBOX_API_KEY)", cmdMCP},
		{"reset-password", "reset an account's password (local recovery)", cmdResetPassword},
		{"version", "print the version", func(_ []string, out, _ io.Writer) int {
			fmt.Fprintf(out, "llbox %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
			return 0
		}},
	}
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		usage(stdout)
		return 0
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		// Bare `llbox` (or `llbox --data-dir X`) runs the node, so a
		// double-click or a service manager needs no subcommand.
		return cmdServe(args, stdout, stderr)
	}
	for _, c := range commands() {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "llbox: unknown command %q\n\n", args[0])
	usage(stderr)
	return 2
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: llbox <command> [flags]\n\nCommands:")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-15s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(w, "\nRun `llbox <command> -h` for a command's flags.")
}

// newFlags creates a flag set that prints errors to stderr.
func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("llbox "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// dataDirFlag registers --data-dir and returns a resolver for its value.
func dataDirFlag(fs *flag.FlagSet) func() string {
	v := fs.String("data-dir", "", "data directory (default: $LLBOX_DATA_DIR, else the installed or per-user location)")
	return func() string { return resolveDataDir(*v) }
}

// resolveDataDir picks the data directory: explicit flag, then
// $LLBOX_DATA_DIR, then the system location if only it exists, else the
// per-user location.
func resolveDataDir(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if env := os.Getenv("LLBOX_DATA_DIR"); env != "" {
		return env
	}
	user, system := paths.DataDir(paths.User), paths.DataDir(paths.System)
	if !exists(user) && exists(system) {
		return system
	}
	return user
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ---- serve ---------------------------------------------------------------

func cmdServe(args []string, _, stderr io.Writer) int {
	fs := newFlags("serve", stderr)
	dataDir := dataDirFlag(fs)
	if fs.Parse(args) != nil {
		return 2
	}
	ctx := context.Background()
	n, err := node.Open(ctx, dataDir(), version, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "llbox:", err)
		return 1
	}
	err = svc.Run(svc.Program{
		Start: func() error { return n.Start(ctx) },
		Stop: func() error {
			sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return n.Shutdown(sctx)
		},
	})
	if err != nil {
		fmt.Fprintln(stderr, "llbox:", err)
		return 1
	}
	if n.Hotswapping() {
		if err := reexecSelf(); err != nil {
			fmt.Fprintln(stderr, "llbox: hotswap exec failed:", err)
			return 1
		}
	}
	return 0
}

// ---- install / uninstall ---------------------------------------------------

func scopeFlags(fs *flag.FlagSet) (user, system *bool) {
	return fs.Bool("user", false, "per-user service (default on Linux/macOS)"),
		fs.Bool("system", false, "machine-wide service (always used on Windows)")
}

func pickScope(user, system bool) (paths.Scope, error) {
	switch {
	case user && system:
		return 0, errors.New("choose either --user or --system")
	case runtime.GOOS == "windows":
		if user {
			return 0, errors.New("Windows services are machine-wide; use --system (run as administrator)")
		}
		return paths.System, nil
	case system:
		return paths.System, nil
	default:
		return paths.User, nil
	}
}

// lingerNote: a Linux per-user service lives only while its user is logged in.
const lingerNote = "To keep it running when you're logged out, and to start it when the computer starts, run this once:\n  loginctl enable-linger $USER"

func needsLinger(scope paths.Scope) bool { return runtime.GOOS == "linux" && scope == paths.User }

func cmdInstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("install", stderr)
	user, system := scopeFlags(fs)
	here := fs.Bool("here", false, "run the binary from its current location instead of copying it")
	dir := fs.String("data-dir", "", "data directory (default: the standard location for the scope)")
	runAs := fs.String("run-as", "", "Linux/macOS --system only: account the service runs as (default: the user who ran sudo)")
	if fs.Parse(args) != nil {
		return 2
	}
	scope, err := pickScope(*user, *system)
	if err != nil {
		fmt.Fprintln(stderr, "llbox:", err)
		return 2
	}
	dd := *dir
	if dd == "" {
		dd = paths.DataDir(scope)
	}
	if err := checkService(svc.InstallOptions{Scope: scope, Here: *here, DataDir: *dir, RunAs: *runAs}); err != nil {
		fmt.Fprintln(stderr, "llbox install:", err)
		return 1
	}
	offerInit(stdout, dd)
	res, err := svc.Install(svc.InstallOptions{Scope: scope, Here: *here, DataDir: *dir, RunAs: *runAs})
	if err != nil {
		fmt.Fprintln(stderr, "llbox install:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Installed %s (%s)\n  binary: %s\n  data:   %s\n", res.ServiceName, res.Manager, res.BinaryPath, res.DataDir)
	fmt.Fprintln(stdout, "\nThe service is starting. Open the UI at http://127.0.0.1:8470 (or your configured llbox port).")
	fmt.Fprintf(stdout, "If no owner account exists yet, get the setup code with:\n  llbox setup-code --data-dir %q\n", res.DataDir)
	if needsLinger(scope) {
		fmt.Fprintln(stdout, "\n"+lingerNote)
	}
	return 0
}

func cmdUninstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("uninstall", stderr)
	user, system := scopeFlags(fs)
	purge := fs.Bool("purge", false, "also delete the data directory (accounts, keys, history, config)")
	yes := fs.Bool("yes", false, "don't ask for confirmation")
	dir := fs.String("data-dir", "", "data directory to purge (default: the standard location for the scope)")
	if fs.Parse(args) != nil {
		return 2
	}
	scope, err := uninstallScope(*user, *system)
	if err != nil {
		fmt.Fprintln(stderr, "llbox uninstall:", err)
		return 2
	}
	dataDir := *dir
	if dataDir == "" {
		dataDir = paths.DataDir(scope)
	}
	if *purge && !*yes {
		if !confirm(stdout, fmt.Sprintf("Permanently delete %s (all accounts, keys, history and config)?", dataDir)) {
			fmt.Fprintln(stdout, "Aborted.")
			return 1
		}
	}
	err = svc.Uninstall(svc.UninstallOptions{Scope: scope, Purge: *purge, DataDir: dataDir})
	if errors.Is(err, svc.ErrBinaryKept) {
		fmt.Fprintln(stdout, "Service removed.", err)
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "llbox uninstall:", err)
		return 1
	}
	fmt.Fprintln(stdout, "llbox service removed.")
	if *purge {
		fmt.Fprintln(stdout, "Data deleted:", dataDir)
	}
	return 0
}

// uninstallScope uses the explicit flag, else whichever scope is installed.
func uninstallScope(user, system bool) (paths.Scope, error) {
	if user || system || runtime.GOOS == "windows" {
		return pickScope(user, system)
	}
	var found []paths.Scope
	for _, s := range []paths.Scope{paths.User, paths.System} {
		if st, err := svc.QueryStatus(s); err == nil && st.Installed {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return 0, errors.New("llbox is not installed as a service")
	case 1:
		return found[0], nil
	default:
		return 0, errors.New("llbox is installed both per-user and system-wide; pass --user or --system")
	}
}

func confirm(w io.Writer, question string) bool {
	fmt.Fprintf(w, "%s [y/N] ", question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

// ---- doctor ----------------------------------------------------------------

func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("doctor", stderr)
	dataDir := dataDirFlag(fs)
	fix := fs.Bool("fix", false, "fix what can be fixed safely (data directory only)")
	if fs.Parse(args) != nil {
		return 2
	}
	checks := doctor.Run(context.Background(), doctor.Options{DataDir: dataDir(), Fix: *fix})
	icon := map[doctor.Level]string{doctor.OK: "ok  ", doctor.Info: "info", doctor.Warn: "WARN", doctor.Fail: "FAIL"}
	for _, c := range checks {
		fixed := ""
		if c.Fixed {
			fixed = " (fixed)"
		}
		fmt.Fprintf(stdout, "[%s] %-13s %s%s\n", icon[c.Level], c.Name, c.Detail, fixed)
		for _, f := range c.Findings {
			fmt.Fprintf(stdout, "         %s: %s\n", icon[f.Level], f.Message)
		}
	}
	switch doctor.Worst(checks) {
	case doctor.Fail:
		return 1
	default:
		return 0
	}
}

// ---- local recovery --------------------------------------------------------

// openAuth opens the node database directly. This works while the node is
// running (SQLite WAL), and requires filesystem access to the data
// directory, which is the trust boundary for local recovery.
func openAuth(dataDir string) (*auth.Service, func(), error) {
	l := paths.In(dataDir)
	if !exists(l.Database) {
		return nil, nil, fmt.Errorf("no database at %s (start llbox once, or pass --data-dir)", l.Database)
	}
	// No migrations here: a running node owns schema upgrades.
	db, err := store.Open(context.Background(), l.Database, store.NoMigrate())
	if err != nil {
		return nil, nil, err
	}
	return auth.New(db, auth.Options{}), func() { db.Close() }, nil
}

func cmdSetupCode(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("setup-code", stderr)
	dataDir := dataDirFlag(fs)
	if fs.Parse(args) != nil {
		return 2
	}
	a, closeDB, err := openAuth(dataDir())
	if err != nil {
		fmt.Fprintln(stderr, "llbox setup-code:", err)
		return 1
	}
	defer closeDB()
	code, err := a.IssueSetupCode(context.Background())
	if errors.Is(err, auth.ErrSetupNotNeeded) {
		fmt.Fprintln(stderr, "Setup is already complete. To regain access, use `llbox reset-password <username>`.")
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, "llbox setup-code:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Setup code (valid 24h, replaces any previous code):\n\n    %s\n", code)
	return 0
}

func cmdResetPassword(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("reset-password", stderr)
	dataDir := dataDirFlag(fs)
	fromStdin := fs.Bool("password-stdin", false, "read the new password from stdin instead of prompting")
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: llbox reset-password [--data-dir DIR] [--password-stdin] <username>")
		return 2
	}
	username := fs.Arg(0)
	a, closeDB, err := openAuth(dataDir())
	if err != nil {
		fmt.Fprintln(stderr, "llbox reset-password:", err)
		return 1
	}
	defer closeDB()
	ctx := context.Background()
	accs, err := a.ListAccounts(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "llbox reset-password:", err)
		return 1
	}
	var acc *auth.Account
	for i := range accs {
		if strings.EqualFold(accs[i].Username, username) {
			acc = &accs[i]
		}
	}
	if acc == nil {
		fmt.Fprintf(stderr, "llbox reset-password: no account named %q\n", username)
		return 1
	}
	pw, err := readNewPassword(*fromStdin, stdout)
	if err != nil {
		fmt.Fprintln(stderr, "llbox reset-password:", err)
		return 1
	}
	if err := a.SetPassword(ctx, acc.ID, pw); err != nil {
		fmt.Fprintln(stderr, "llbox reset-password:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Password for %s reset; all of its sessions were signed out.\n", acc.Username)
	return 0
}

func readNewPassword(fromStdin bool, out io.Writer) (string, error) {
	if fromStdin || !term.IsTerminal(int(os.Stdin.Fd())) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(out, "New password: ")
	a, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	fmt.Fprint(out, "Repeat:       ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passwords do not match")
	}
	return string(a), nil
}

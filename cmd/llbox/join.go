package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/fsperm"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/node"
	"github.com/amenyxia/llbox/internal/paths"
	"github.com/amenyxia/llbox/internal/store"
	"github.com/amenyxia/llbox/internal/svc"
)

// installService is svc.Install; tests replace it so no service is ever
// installed on the machine that runs them.
var installService = svc.Install

// checkService says beforehand why that can't work, so a join that can't
// finish changes nothing.
var checkService = svc.Check

// joinOptions are the answers to `llbox join`.
type joinOptions struct {
	Code       string
	DataDir    string // "" = the standard place for the scope
	Foreground bool
	Yes        bool
	Scope      paths.Scope
	RunAs      string // Linux/macOS --system: the account the service runs as
	// Interactive: stdin is a terminal, so a question may be asked.
	Interactive bool
	// Confirm asks a yes/no question (nil = the terminal).
	Confirm func(question string) bool
	// WaitFor is how long to wait for the node to start (0 = a minute).
	WaitFor time.Duration
}

func cmdJoin(args []string, stdout, stderr io.Writer) int {
	code, flags := splitFirstArg(args)
	fs := newFlags("join", stderr)
	dir := fs.String("data-dir", "", "data directory (default: the standard location)")
	foreground := fs.Bool("foreground", false, "run llbox in this window instead of installing it as a service (stop it with Ctrl-C)")
	yes := fs.Bool("yes", false, "don't ask for confirmation")
	user, system := scopeFlags(fs)
	runAs := fs.String("run-as", "", "Linux/macOS --system only: account the service runs as (default: the user who ran sudo)")
	if fs.Parse(flags) != nil {
		return 2
	}
	if code == "" && fs.NArg() == 1 {
		code = fs.Arg(0)
	} else if fs.NArg() > 0 {
		code = "" // too many arguments
	}
	if code == "" {
		fmt.Fprintln(stderr, "usage: llbox join <code> [--foreground] [--yes] [--data-dir DIR] [--user|--system [--run-as USER]]\n\nGet the line to run from one of your own computers: web interface -> Network -> Link a computer, or `llbox link invite`.")
		return 2
	}
	scope, err := pickScope(*user, *system)
	if err != nil {
		fmt.Fprintln(stderr, "llbox join:", err)
		return 2
	}
	o := joinOptions{Code: strings.TrimSpace(code), DataDir: *dir, Foreground: *foreground, Yes: *yes, Scope: scope, RunAs: *runAs, Interactive: stdinIsTerminal()}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runJoin(ctx, stdout, stderr, o); err != nil {
		fmt.Fprintln(stderr, "llbox join:", err)
		return 1
	}
	return 0
}

// localSummary counts what this machine already holds: accounts (a member
// join replaces them), and models and engines (they stay).
func localSummary(dataDir string) (accounts, models, installs int) {
	l := paths.In(dataDir)
	if !exists(l.Database) {
		return 0, 0, 0
	}
	db, err := store.Open(context.Background(), l.Database, store.NoMigrate())
	if err != nil {
		return 0, 0, 0
	}
	defer db.Close()
	for q, p := range map[string]*int{"accounts": &accounts, "models": &models, "installs": &installs} {
		db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM "+q).Scan(p)
	}
	return
}

// joinChanges is what the code asks of config.yaml, as edits against cur.
func joinChanges(cur *config.Config, cs mesh.CodeSetup) []change {
	var changes []change
	add := func(label string, path []string, old, val string) {
		if val != "" && val != old {
			changes = append(changes, change{config.Edit{Path: path, Value: val}, label, old, val})
		}
	}
	add("Computer name", []string{"node", "name"}, cur.Node.Name, cs.Name)
	if cs.Worker {
		add("Web interface", []string{"ui", "mode"}, cur.UI.Mode, config.UIOff)
	} else {
		add("Web interface", []string{"ui", "mode"}, cur.UI.Mode, cs.Ui)
	}
	// The link port has to be open for the other computers to reach this one.
	host, port, err := net.SplitHostPort(cur.Listen.Llbox)
	switch {
	case cs.Port != 0:
		add("Link port", []string{"listen", "llbox"}, cur.Listen.Llbox, fmt.Sprintf("0.0.0.0:%d", cs.Port))
	case err == nil && (host == "127.0.0.1" || host == "localhost" || host == "::1"):
		add("Link port", []string{"listen", "llbox"}, cur.Listen.Llbox, "0.0.0.0:"+port)
	}
	if cs.Address != "" && strings.Join(cur.MeshAddresses(), ", ") != cs.Address {
		changes = append(changes, change{config.Edit{Path: []string{"mesh", "addresses"}, Value: []string{cs.Address}},
			"Address your computers use", strings.Join(cur.MeshAddresses(), ", "), cs.Address})
		if cur.Mesh.URL != "" { // the older single address would be shadowed
			changes = append(changes, change{config.Edit{Path: []string{"mesh", "url"}, Value: ""}, "Older single address", cur.Mesh.URL, "(removed)"})
		}
	}
	return changes
}

// runJoin sets this machine up from the code, whether it is one of the owner's
// own computers or a worker: it writes the settings, starts llbox (as a
// service, or here with Foreground) and joins. With Foreground it keeps serving
// until ctx ends.
func runJoin(ctx context.Context, stdout, stderr io.Writer, o joinOptions) error {
	cs, err := mesh.ParseCode(o.Code)
	if err != nil {
		return err
	}
	dataDir := o.DataDir
	if dataDir == "" {
		if o.Foreground {
			dataDir = resolveDataDir("")
		} else {
			dataDir = paths.DataDir(o.Scope)
		}
	}
	l := paths.In(dataDir)

	// Already part of a mesh: that has to be undone on purpose.
	if names, err := linkedComputers(dataDir); err != nil {
		return err
	} else if len(names) > 0 {
		what := "one of your computers"
		if cs.Worker {
			what = "a worker"
		}
		return fmt.Errorf("this computer is already linked to %s. Run `llbox status` to see it. To set it up as %s anyway, first unlink it: `llbox link remove %s` here, or remove it from the other computer's Network page", strings.Join(names, ", "), what, names[0])
	}

	if !o.Foreground {
		if err := checkService(svc.InstallOptions{Scope: o.Scope, DataDir: o.DataDir, RunAs: o.RunAs}); err != nil {
			return err
		}
	}

	cur, err := config.Load(l.Config)
	if err != nil {
		return err
	}
	changes := joinChanges(cur, cs)
	ask := o.Confirm
	if ask == nil {
		ask = func(q string) bool { return confirm(stdout, q) }
	}
	if exists(l.Config) && len(changes) > 0 {
		fmt.Fprintf(stdout, "This computer already has settings. Joining will change %s:\n", l.Config)
		for _, c := range changes {
			old := c.old
			if old == "" {
				old = "(not set)"
			}
			fmt.Fprintf(stdout, "  %-30s %s -> %s\n", c.label+":", old, c.new)
		}
		if !o.Yes && o.Interactive && !ask("Go ahead?") {
			return errors.New("cancelled; nothing was changed")
		}
	}
	// A member takes over the group's accounts, keys and settings.
	if !cs.Worker {
		if accounts, models, installs := localSummary(dataDir); accounts > 0 {
			fmt.Fprintf(stdout, "This computer has %s of its own. Joining replaces them with the accounts, keys and settings of the computers you join; you'll sign in with an account from there. Its models and engines (%d and %d) stay.\n",
				plural(accounts, "account", "accounts"), models, installs)
			if !o.Yes && !o.Interactive {
				// Nobody to ask: replacing accounts is never done silently.
				return errors.New("this would replace this computer's accounts, and there is no one to ask here; run it again with --yes if that is what you want")
			}
			if !o.Yes && !ask("Replace them?") {
				return errors.New("cancelled; nothing was changed")
			}
		}
	}
	if err := fsperm.SecureDir(l.Dir); err != nil {
		return err
	}
	if len(changes) > 0 {
		edits := make([]config.Edit, len(changes))
		for i, c := range changes {
			edits[i] = c.edit
		}
		if err := config.SetMany(l.Config, edits...); err != nil {
			return err
		}
	}

	wait := o.WaitFor
	if wait == 0 {
		wait = time.Minute
	}
	c := newConsole(dataDir)
	if o.Foreground {
		n, err := node.Open(ctx, dataDir, version, noSetupCode{stderr})
		if err != nil {
			return err
		}
		if err := n.Start(ctx); err != nil {
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			n.Shutdown(sctx)
			return err
		}
		defer func() {
			sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			n.Shutdown(sctx)
		}()
		if err := joinNow(ctx, c, stdout, o.Code, wait); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "\nllbox is running in this window. Press Ctrl-C to stop it.")
		<-ctx.Done()
		return nil
	}

	res, err := installService(svc.InstallOptions{Scope: o.Scope, DataDir: o.DataDir, RunAs: o.RunAs})
	if errors.Is(err, svc.ErrAlreadyInstalled) {
		return errors.New("llbox is already installed as a service on this computer. Remove it first with `llbox uninstall` (your data is kept), then run this again; or use --foreground to run it here instead")
	}
	if err != nil {
		return err
	}
	if needsLinger(o.Scope) {
		fmt.Fprintf(stdout, "Installed llbox as a background service (%s). It starts now and whenever you log in.\n%s\n", res.Manager, lingerNote)
	} else {
		fmt.Fprintf(stdout, "Installed llbox as a background service (%s). It starts now and after every restart.\n", res.Manager)
	}
	if res.DataDir != "" && res.DataDir != dataDir {
		c = newConsole(res.DataDir)
	}
	return joinNow(ctx, c, stdout, o.Code, wait)
}

// noSetupCode passes on everything a node prints except the first-run setup
// code: this computer is about to adopt its group's accounts, so a code to
// make a first account would only confuse.
type noSetupCode struct{ w io.Writer }

func (n noSetupCode) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("First-run setup")) {
		return len(p), nil
	}
	return n.w.Write(p)
}

// joinAnswer is what the node says after joining.
type joinAnswer struct {
	Peer      struct{ Name string } `json:"peer"`
	Worker    bool                  `json:"worker"`
	Reachable *bool                 `json:"reachable"`
	Problem   string                `json:"problem"`
	Address   string                `json:"address"`
	Replace   *struct {
		Name   string `json:"name"`
		Prefix string `json:"prefix"`
	} `json:"replace"`
	Restore *struct {
		From     string   `json:"from"`
		Restored []string `json:"restored"`
		Installs []struct {
			ID      string `json:"id"`
			State   string `json:"state"`
			Message string `json:"message"`
		} `json:"installs"`
		Attention []string `json:"attention"`
		Skipped   []string `json:"skipped"`
	} `json:"restore"`
	RestoreProblem string `json:"restore_problem"`
}

// joinNow waits for the node to answer, joins with code and says in plain
// words how it went.
func joinNow(ctx context.Context, c *console, stdout io.Writer, code string, wait time.Duration) error {
	if err := waitForNode(ctx, c, wait); err != nil {
		return err
	}
	var res joinAnswer
	if err := c.do("POST", "/mesh/join", map[string]string{"code": code}, &res); err != nil {
		return fmt.Errorf("couldn't link to the other computer: %w\nMake a new line to run on your own computer (codes work once and expire after 15 minutes)", err)
	}
	printJoined(ctx, c, stdout, &res)
	return nil
}

// printJoined tells what joining did.
func printJoined(ctx context.Context, c *console, stdout io.Writer, res *joinAnswer) {
	member := res.Peer.Name
	if member == "" {
		member = "your computer"
	}
	what := "computer"
	if res.Worker {
		what = "worker"
		fmt.Fprintf(stdout, "Linked: this computer is now a worker for %s.\nManage it from %s's web page (Network).\n", member, member)
	} else {
		fmt.Fprintf(stdout, "Linked: this computer is now one of %s's computers.\n", member)
		var ui struct{ Mode string }
		if c != nil && c.do("GET", "/system/ui", nil, &ui) == nil && ui.Mode != "off" {
			fmt.Fprintf(stdout, "Its web interface is %s. Sign in with an account from %s (this computer's own accounts were replaced); `llbox status` shows the address.\n", uiModeWords[ui.Mode], member)
		} else {
			fmt.Fprintf(stdout, "Its web interface is off. Manage it from %s's web page (Network), or run `llbox ui on` here.\n", member)
		}
	}
	if r := res.Replace; r != nil {
		fmt.Fprintf(stdout, "\nIt took over from %s: same name, same model prefix (%s). %s can't come back with its old identity.\n", r.Name, orDefault(r.Prefix, "none"), r.Name)
		printRestore(stdout, res)
	}
	if res.Reachable != nil && !*res.Reachable {
		// Without an address its members can use, it connects to them and
		// they send their requests back through that connection.
		if c != nil && waitForOwnLink(ctx, c, 20*time.Second) {
			fmt.Fprintf(stdout, "\nYour computers can't reach this %s directly, so it keeps a connection open to them instead. That works, but opening port %s is faster.\n", what, portOfAddress(res.Address))
			return
		}
		fmt.Fprintf(stdout, "\nOne problem: %s\nThe %s is paired; it shows as online as soon as that is fixed.\n", res.Problem, what)
	}
}

// printRestore says what restoring the old computer's backup did.
func printRestore(stdout io.Writer, res *joinAnswer) {
	if res.RestoreProblem != "" {
		fmt.Fprintf(stdout, "\n%s\n", res.RestoreProblem)
		return
	}
	r := res.Restore
	if r == nil {
		return
	}
	fmt.Fprintf(stdout, "\nRestored from %s's backup:\n", r.From)
	for _, s := range r.Restored {
		fmt.Fprintf(stdout, "  - %s\n", s)
	}
	if len(r.Restored) == 0 && len(r.Installs) == 0 {
		fmt.Fprintln(stdout, "  (nothing: the backup was empty)")
	}
	if len(r.Installs) > 0 {
		fmt.Fprintln(stdout, "\nEngines:")
		for _, in := range r.Installs {
			fmt.Fprintf(stdout, "  - %s: %s\n", in.ID, in.Message)
		}
		fmt.Fprintln(stdout, "Reinstalling takes a while; watch it in Activity (web interface) or `llbox status`.")
	}
	if len(r.Attention) > 0 {
		fmt.Fprintln(stdout, "\nNeeds your attention:")
		for _, s := range r.Attention {
			fmt.Fprintf(stdout, "  - %s\n", s)
		}
	}
	if len(r.Skipped) > 0 {
		fmt.Fprintln(stdout, "\nNot restored:")
		for _, s := range r.Skipped {
			fmt.Fprintf(stdout, "  - %s\n", s)
		}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// portOfAddress is the port of a base address like http://host:8470.
func portOfAddress(addr string) string {
	if u, err := url.Parse(addr); err == nil && u.Port() != "" {
		return u.Port()
	}
	return strconv.Itoa(mesh.DefaultWorkerPort)
}

// waitForOwnLink waits until this computer holds a connection open to one of
// its members (and the member says it reaches this one through it).
func waitForOwnLink(ctx context.Context, c *console, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		var st struct {
			Peers []struct {
				RevokedAt  *int64 `json:"revoked_at"`
				ReverseOut bool   `json:"reverse_out"`
				Via        string `json:"via"`
			} `json:"peers"`
		}
		if err := c.do("GET", "/mesh", nil, &st); err == nil {
			for _, p := range st.Peers {
				if p.RevokedAt == nil && p.ReverseOut {
					return true
				}
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// waitForNode waits until the node of c's data directory answers.
func waitForNode(ctx context.Context, c *console, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		var ui struct{ Mode string }
		err := c.do("GET", "/system/ui", nil, &ui)
		if err == nil {
			return nil
		}
		var nr *notRunningError
		if !errors.As(err, &nr) || nr.why != "" {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("llbox didn't start within %s; look at its log in %s", wait.Round(time.Second), paths.In(c.dataDir).LogDir)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// linkedComputers lists the computers this machine is linked to: from the
// running node, or from its database when it isn't running.
func linkedComputers(dataDir string) ([]string, error) {
	c := newConsole(dataDir)
	var m struct {
		Revoked bool `json:"revoked"`
		Peers   []struct {
			Name      string `json:"name"`
			RevokedAt *int64 `json:"revoked_at"`
		} `json:"peers"`
	}
	err := c.do("GET", "/mesh", nil, &m)
	var nr *notRunningError
	switch {
	case err == nil:
		if m.Revoked {
			return nil, nil // it was removed: nothing left to be linked to
		}
		var names []string
		for _, p := range m.Peers {
			if p.RevokedAt == nil {
				names = append(names, p.Name)
			}
		}
		return names, nil
	case errors.As(err, &nr):
		if nr.why != "" {
			return nil, err
		}
	default:
		return nil, err
	}
	l := paths.In(dataDir)
	if !exists(l.Database) {
		return nil, nil
	}
	db, err := store.Open(context.Background(), l.Database, store.NoMigrate())
	if err != nil {
		return nil, nil // not a database we can read: the node will say so when it starts
	}
	defer db.Close()
	rows, err := db.QueryContext(context.Background(), "SELECT name FROM mesh_peers WHERE revoked_at IS NULL ORDER BY name")
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			names = append(names, n)
		}
	}
	return names, nil
}

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// workerOptions are the answers to `llbox worker`.
type workerOptions struct {
	Code       string
	DataDir    string // "" = the standard place for the scope
	Foreground bool
	Yes        bool
	Scope      paths.Scope
	// Interactive: stdin is a terminal, so a question may be asked.
	Interactive bool
	// Confirm asks a yes/no question (nil = the terminal).
	Confirm func(question string) bool
	// WaitFor is how long to wait for the node to start (0 = a minute).
	WaitFor time.Duration
}

func cmdWorker(args []string, stdout, stderr io.Writer) int {
	code, flags := splitFirstArg(args)
	fs := newFlags("worker", stderr)
	dir := fs.String("data-dir", "", "data directory (default: the standard location)")
	foreground := fs.Bool("foreground", false, "run llbox in this window instead of installing it as a service (stop it with Ctrl-C)")
	yes := fs.Bool("yes", false, "don't ask for confirmation")
	user, system := scopeFlags(fs)
	if fs.Parse(flags) != nil {
		return 2
	}
	if code == "" && fs.NArg() == 1 {
		code = fs.Arg(0)
	} else if fs.NArg() > 0 {
		code = "" // too many arguments
	}
	if code == "" {
		fmt.Fprintln(stderr, "usage: llbox worker <code> [--foreground] [--yes] [--data-dir DIR]\n\nGet the line to run from your own computer: web interface -> Network -> Link a computer -> A worker, or `llbox link invite --worker`.")
		return 2
	}
	scope, err := pickScope(*user, *system)
	if err != nil {
		fmt.Fprintln(stderr, "llbox worker:", err)
		return 2
	}
	o := workerOptions{Code: strings.TrimSpace(code), DataDir: *dir, Foreground: *foreground, Yes: *yes, Scope: scope, Interactive: stdinIsTerminal()}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runWorker(ctx, stdout, stderr, o); err != nil {
		fmt.Fprintln(stderr, "llbox worker:", err)
		return 1
	}
	return 0
}

// runWorker turns this machine into a worker of the mesh behind o.Code: it
// writes the settings, starts llbox (as a service, or here with Foreground)
// and joins. With Foreground it keeps serving until ctx ends.
func runWorker(ctx context.Context, stdout, stderr io.Writer, o workerOptions) error {
	ws, ok := mesh.CodeWorkerSetup(o.Code)
	if !ok {
		if _, _, err := mesh.CodeInviter(o.Code); err != nil {
			return err
		}
		return errors.New("that code adds one of your own computers, not a worker. For a worker, make the line to run in the web interface (Network -> Link a computer -> A worker), or with `llbox link invite --worker`")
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
		return fmt.Errorf("this computer is already linked to %s. Run `llbox status` to see it. To set it up as a worker anyway, first unlink it: `llbox link remove %s` here, or remove it from the other computer's Network page", strings.Join(names, ", "), names[0])
	}

	cur, err := config.Load(l.Config)
	if err != nil {
		return err
	}
	var changes []change
	add := func(label string, path []string, old, val string) {
		if val != "" && val != old {
			changes = append(changes, change{config.Edit{Path: path, Value: val}, label, old, val})
		}
	}
	add("Computer name", []string{"node", "name"}, cur.Node.Name, ws.Name)
	add("Web interface", []string{"ui", "mode"}, cur.UI.Mode, config.UIOff)
	add("Link port", []string{"listen", "llbox"}, cur.Listen.Llbox, fmt.Sprintf("0.0.0.0:%d", ws.Port))
	if ws.Address != "" && strings.Join(cur.MeshAddresses(), ", ") != ws.Address {
		changes = append(changes, change{config.Edit{Path: []string{"mesh", "addresses"}, Value: []string{ws.Address}},
			"Address your computers use", strings.Join(cur.MeshAddresses(), ", "), ws.Address})
		if cur.Mesh.URL != "" { // the older single address would be shadowed
			changes = append(changes, change{config.Edit{Path: []string{"mesh", "url"}, Value: ""}, "Older single address", cur.Mesh.URL, "(removed)"})
		}
	}
	if exists(l.Config) && len(changes) > 0 {
		fmt.Fprintf(stdout, "This computer already has settings. Setting it up as a worker will change %s:\n", l.Config)
		for _, c := range changes {
			old := c.old
			if old == "" {
				old = "(not set)"
			}
			fmt.Fprintf(stdout, "  %-30s %s -> %s\n", c.label+":", old, c.new)
		}
		if !o.Yes && o.Interactive {
			ask := o.Confirm
			if ask == nil {
				ask = func(q string) bool { return confirm(stdout, q) }
			}
			if !ask("Go ahead?") {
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
		n, err := node.Open(ctx, dataDir, version, stderr)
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
		if err := joinAsWorker(ctx, c, stdout, o.Code, wait); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "\nllbox is running in this window. Press Ctrl-C to stop it.")
		<-ctx.Done()
		return nil
	}

	res, err := installService(svc.InstallOptions{Scope: o.Scope, DataDir: o.DataDir})
	if errors.Is(err, svc.ErrAlreadyInstalled) {
		return errors.New("llbox is already installed as a service on this computer. Remove it first with `llbox uninstall` (your data is kept), then run this again; or use --foreground to run it here instead")
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Installed llbox as a background service (%s). It starts now and after every restart.\n", res.Manager)
	if res.DataDir != "" && res.DataDir != dataDir {
		c = newConsole(res.DataDir)
	}
	return joinAsWorker(ctx, c, stdout, o.Code, wait)
}

// joinAsWorker waits for the node to answer, joins with code and says in
// plain words how it went.
func joinAsWorker(ctx context.Context, c *console, stdout io.Writer, code string, wait time.Duration) error {
	if err := waitForNode(ctx, c, wait); err != nil {
		return err
	}
	var res struct {
		Peer      struct{ Name string } `json:"peer"`
		Reachable *bool                 `json:"reachable"`
		Problem   string                `json:"problem"`
		Address   string                `json:"address"`
	}
	if err := c.do("POST", "/mesh/join", map[string]string{"code": code}, &res); err != nil {
		return fmt.Errorf("couldn't link to the other computer: %w\nMake a new line to run on your own computer (codes work once and expire after 15 minutes)", err)
	}
	member := res.Peer.Name
	if member == "" {
		member = "your computer"
	}
	fmt.Fprintf(stdout, "Linked: this computer is now a worker for %s.\nManage it from %s's web page (Network).\n", member, member)
	if res.Reachable != nil && !*res.Reachable {
		// Without an address its members can use, it connects to them and
		// they send their requests back through that connection.
		if waitForOwnLink(ctx, c, 20*time.Second) {
			fmt.Fprintf(stdout, "\nYour computers can't reach this worker directly, so it keeps a connection open to them instead. That works, but opening port %s is faster.\n", portOfAddress(res.Address))
			return nil
		}
		fmt.Fprintf(stdout, "\nOne problem: %s\nThe worker is paired; it shows as online as soon as that is fixed.\n", res.Problem)
	}
	return nil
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

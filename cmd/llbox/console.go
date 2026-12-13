package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/node"
)

// ---- control-socket client ---------------------------------------------------

// console talks to the running node of one data directory over its control
// socket, as the owner.
type console struct {
	dataDir string
	hc      *http.Client
}

func newConsole(dataDir string) *console {
	sock := node.ControlSocketPath(dataDir)
	return &console{dataDir: dataDir, hc: &http.Client{
		Timeout: 5 * time.Minute, // joining another computer can take a while
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
			DisableKeepAlives: true,
		},
	}}
}

// notRunningError is returned when no node answers on the control socket.
type notRunningError struct{ dataDir, why string }

func (e *notRunningError) Error() string {
	if e.why != "" {
		return e.why
	}
	return fmt.Sprintf("llbox isn't running for %s. Start it with `llbox serve` (or the installed service).", e.dataDir)
}

// do sends a request to /api/v2<path>. in is JSON-encoded when non-nil; the
// reply is decoded into out when non-nil.
func (c *console) do(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://llbox-console/api/v2"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return c.dialError(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error.Message != "" {
			return &apiError{Code: e.Error.Code, Message: e.Error.Message}
		}
		return fmt.Errorf("unexpected answer from llbox: %s", resp.Status)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// apiError is an error answer from the running llbox.
type apiError struct{ Code, Message string }

func (e *apiError) Error() string { return e.Message }

func (c *console) dialError(err error) error {
	sock := node.ControlSocketPath(c.dataDir)
	if len(sock) > 100 {
		return &notRunningError{why: fmt.Sprintf("The data directory path is too long for llbox's control socket (%s). Use a shorter --data-dir.", sock)}
	}
	var ne *net.OpError
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || (errors.As(err, &ne) && ne.Op == "dial") {
		return &notRunningError{dataDir: c.dataDir}
	}
	return err
}

// runConsole parses flags (plus --data-dir), then runs the command the
// setup function returns against the node's control socket.
func runConsole(name string, args []string, stderr io.Writer, setup func(fs *flag.FlagSet) func(c *console) error) int {
	fs := newFlags(name, stderr)
	dataDir := dataDirFlag(fs)
	run := setup(fs)
	if fs.Parse(args) != nil {
		return 2
	}
	if err := run(newConsole(dataDir())); err != nil {
		fmt.Fprintln(stderr, "llbox "+name+":", err)
		return 1
	}
	return 0
}

// ---- status ------------------------------------------------------------------

type statusReport struct {
	Node    string `json:"node"`
	Version string `json:"version"`
	Uptime  int64  `json:"uptime_seconds"`
	DataDir string `json:"data_dir"`
	UI      struct {
		Mode string `json:"mode"`
		URL  string `json:"url"`
	} `json:"web_ui"`
	Role       string        `json:"role"` // "member" or "worker"
	GatewayURL string        `json:"gateway_url"`
	MeshURL    string        `json:"mesh_url"`
	Addresses  []string      `json:"mesh_addresses"`
	Encryption string        `json:"mesh_encryption,omitempty"` // required | optional
	Prefix     string        `json:"model_prefix,omitempty"`    // this computer's, once linked
	NodeID     string        `json:"-"`
	Computers  []linkedPeer  `json:"linked_computers"`
	Models     []string      `json:"loaded_models"`
	Tasks      []runningTask `json:"running_tasks"`
}

type linkedPeer struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	URL      string     `json:"url,omitempty"`
	InUse    string     `json:"in_use,omitempty"`
	Pinned   []string   `json:"pinned,omitempty"`
	Online   bool       `json:"online"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
	Worker   bool       `json:"worker,omitempty"`
	Prefix   string     `json:"model_prefix,omitempty"`
	// Encryption is this computer's setting for the link (auto, always,
	// off); Encrypted says whether the address in use is reached encrypted.
	Encryption string `json:"encryption,omitempty"`
	Encrypted  bool   `json:"encrypted,omitempty"`
	// Via is how it was last reached (direct, reverse, relay); Relay is the
	// computer it is reached through when it has no link of its own.
	Via   string `json:"via,omitempty"`
	Relay string `json:"relay,omitempty"`
	// Backup says when this computer's backup was made ("" = none yet).
	Backup string `json:"backup,omitempty"`
}

type runningTask struct {
	Title    string   `json:"title"`
	Step     string   `json:"step,omitempty"`
	Progress *float64 `json:"progress,omitempty"`
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	return runConsole("status", args, stderr, func(fs *flag.FlagSet) func(*console) error {
		asJSON := fs.Bool("json", false, "print the raw data as JSON")
		return func(c *console) error {
			rep, err := c.status()
			if err != nil {
				return err
			}
			if *asJSON {
				enc := json.NewEncoder(stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printStatus(stdout, rep)
			return nil
		}
	})
}

func (c *console) status() (*statusReport, error) {
	var info struct {
		Node    string `json:"node"`
		Version string `json:"version"`
		Uptime  int64  `json:"uptime_seconds"`
		Listen  struct{ Llbox, Gateway string }
	}
	if err := c.do("GET", "/system/info", nil, &info); err != nil {
		return nil, err
	}
	var ui struct{ Mode string }
	if err := c.do("GET", "/system/ui", nil, &ui); err != nil {
		return nil, err
	}
	var m struct {
		ID         string   `json:"id"`
		Prefix     string   `json:"prefix"`
		URL        string   `json:"url"`
		Encryption string   `json:"encryption"`
		Role       string   `json:"role"`
		Addresses  []string `json:"addresses"`
		Peers      []struct {
			Role           string   `json:"role"`
			Prefix         string   `json:"prefix"`
			ID             string   `json:"id"`
			Name           string   `json:"name"`
			URL            string   `json:"url"`
			InUse          string   `json:"in_use"`
			Pinned         []string `json:"pinned"`
			Encryption     string   `json:"encryption"`
			InUseEncrypted bool     `json:"in_use_encrypted"`
			RevokedAt      *int64   `json:"revoked_at"`
			LastSeen       *int64   `json:"last_seen"`
			Via            string   `json:"via"`
			Relay          string   `json:"relay"`
			Backup         *struct {
				At     int64 `json:"at"`
				Size   int   `json:"size"`
				TooBig bool  `json:"too_big"`
			} `json:"backup"`
		} `json:"peers"`
		Self struct {
			Models []struct {
				Model  string `json:"model"`
				Loaded bool   `json:"loaded"`
			} `json:"models"`
		} `json:"self"`
	}
	if err := c.do("GET", "/mesh", nil, &m); err != nil {
		return nil, err
	}
	var tasks struct {
		Tasks []runningTask `json:"tasks"`
	}
	if err := c.do("GET", "/tasks?status=running", nil, &tasks); err != nil {
		return nil, err
	}

	r := &statusReport{Node: info.Node, Version: info.Version, Uptime: info.Uptime, DataDir: c.dataDir, MeshURL: m.URL, Addresses: m.Addresses, Tasks: tasks.Tasks, Role: m.Role, Encryption: m.Encryption, Prefix: m.Prefix, NodeID: m.ID}
	r.UI.Mode = ui.Mode
	if ui.Mode != "off" {
		r.UI.URL = "http://" + info.Listen.Llbox
	}
	if m.Role != "worker" && info.Listen.Gateway != "" { // a worker doesn't bind the gateway
		r.GatewayURL = "http://" + info.Listen.Gateway
	}
	now := time.Now()
	for _, p := range m.Peers {
		if p.RevokedAt != nil {
			continue
		}
		lp := linkedPeer{ID: p.ID, Name: p.Name, URL: p.URL, InUse: p.InUse, Pinned: p.Pinned, Worker: p.Role == "worker", Prefix: p.Prefix, Encryption: p.Encryption, Encrypted: p.InUseEncrypted, Via: p.Via, Relay: p.Relay}
		if b := p.Backup; b != nil {
			if b.TooBig {
				lp.Backup = "too big to keep"
			} else {
				lp.Backup = ago(time.UnixMilli(b.At)) + " (" + backupSize(b.Size) + ")"
			}
		}
		if p.LastSeen != nil {
			t := time.UnixMilli(*p.LastSeen)
			lp.LastSeen = &t
			lp.Online = now.Sub(t) < 30*time.Second
		}
		r.Computers = append(r.Computers, lp)
	}
	for _, mo := range m.Self.Models {
		if mo.Loaded {
			r.Models = append(r.Models, mo.Model)
		}
	}
	sort.Strings(r.Models)
	return r, nil
}

var uiModeWords = map[string]string{
	"on":    "on (anyone who can reach this address sees the sign-in page)",
	"local": "only from this computer",
	"off":   "off (manage it from another linked computer or this console)",
}

func printStatus(w io.Writer, r *statusReport) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	row("Computer:", r.Node)
	if r.Prefix != "" {
		row("Model prefix:", r.Prefix+" (apps ask for "+r.Prefix+":<model> to use this computer)")
	}
	row("llbox version:", r.Version)
	row("Running for:", (time.Duration(r.Uptime) * time.Second).String())
	row("Data folder:", r.DataDir)
	web := uiModeWords[r.UI.Mode]
	if r.UI.URL != "" {
		web += " at " + r.UI.URL
	}
	if r.Role == "worker" {
		var members []string
		for _, p := range r.Computers {
			if !p.Worker {
				members = append(members, p.Name)
			}
		}
		row("Role:", "worker for "+strings.Join(members, ", ")+" (it serves only the link port: no web interface, no model address)")
		row("Web interface:", "none; manage this worker from one of your computers, or from this console")
	} else {
		row("Web interface:", web)
		if r.GatewayURL != "" {
			row("Model address:", r.GatewayURL+" (apps connect here with an API key)")
		}
	}
	if len(r.Addresses) > 0 {
		row("Other computers use:", strings.Join(r.Addresses, ", "))
	} else if r.Role == "worker" {
		row("Other computers use:", "the address they linked it at (see their Network page; `llbox addresses set` changes it)")
	} else if r.MeshURL != "" {
		row("Other computers use:", r.MeshURL)
	} else {
		row("Other computers use:", "not set (run `llbox addresses set <address>` to let other computers link to this one)")
	}
	if r.Encryption == "optional" {
		row("From the internet:", "accepts unencrypted connections (change with `llbox link encryption --this-computer required`)")
	} else if r.Encryption == "required" {
		row("From the internet:", "only encrypted connections")
	}
	tw.Flush()

	fmt.Fprintln(w, "\nLinked computers:")
	if len(r.Computers) == 0 {
		fmt.Fprintln(w, "  none")
	}
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, p := range r.Computers {
		state := "offline"
		switch {
		case p.Online:
			state = "online"
		case p.LastSeen != nil:
			state = "offline, last seen " + ago(*p.LastSeen)
		}
		name := p.Name
		if p.Worker {
			name += " (worker)"
		}
		if p.Relay != "" && (p.Via == "relay" || p.InUse == "") {
			state += ", through " + p.Relay
		}
		fmt.Fprintf(tw, "  %s\t%s\n", name, state)
	}
	tw.Flush()
	if r.UI.Mode == "off" && r.Role != "worker" && len(r.Computers) == 0 {
		fmt.Fprintln(w, "\nThe web interface is off. Turn it on with `llbox ui on` (or `llbox ui local` for this computer only).")
	}

	fmt.Fprintln(w, "\nLoaded models:")
	if len(r.Models) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, m := range r.Models {
		fmt.Fprintln(w, "  "+m)
	}

	fmt.Fprintln(w, "\nRunning tasks:")
	if len(r.Tasks) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, t := range r.Tasks {
		line := "  " + t.Title
		if t.Progress != nil {
			line += fmt.Sprintf(" (%d%%)", int(*t.Progress*100))
		}
		if t.Step != "" {
			line += " - " + t.Step
		}
		fmt.Fprintln(w, line)
	}
}

// backupSize is a backup's size in plain units.
func backupSize(n int) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func ago(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return "moments ago"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// ---- link ----------------------------------------------------------------------

func cmdLink(args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage: llbox link invite [--worker] [--name N] [--address A] [--port P] [--ui on|local|off] | replace <computer> [--without-restore] | join <code> | list | remove <computer> | pin <computer> <address>... | pin <computer> --clear | prefix <computer> <prefix> | encryption <computer> auto|always|off | encryption --this-computer required|optional")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	rest := args[1:]
	switch args[0] {
	case "invite":
		return runConsole("link invite", rest, stderr, func(fs *flag.FlagSet) func(*console) error {
			worker := fs.Bool("worker", false, "add a worker (a machine you don't fully trust, like a rented server) instead of one of your own computers")
			name := fs.String("name", "", "what to call the new computer (default: its own name; a worker: worker, worker-2, ...)")
			address := fs.String("address", "", "the address your computers use to reach it (default: none for a computer; the address it connects from for a worker)")
			port := fs.Int("port", 0, "the port its llbox listens on (default: as it is; a worker: 8470)")
			ui := fs.String("ui", "", "a computer's web interface: on, local (only on that computer) or off (default: as on this computer)")
			return func(c *console) error {
				if *worker && *ui != "" && *ui != "off" {
					return errors.New("a worker never has a web interface; leave out --ui")
				}
				if *ui != "" {
					if _, ok := uiModeWords[*ui]; !ok {
						return errors.New("--ui is on, local or off")
					}
				}
				req := map[string]any{"worker": *worker, "name": *name, "address": *address, "port": *port, "ui": *ui}
				return printInvite(c, stdout, "/mesh/invite", req, *worker)
			}
		})
	case "replace":
		return linkReplace(rest, stdout, stderr)
	case "join":
		return linkJoin(rest, stdout, stderr)
	case "list":
		return runConsole("link list", rest, stderr, func(fs *flag.FlagSet) func(*console) error {
			return func(c *console) error {
				r, err := c.status()
				if err != nil {
					return err
				}
				if len(r.Computers) == 0 {
					fmt.Fprintln(stdout, "No linked computers. Make a code with `llbox link invite`.")
					return nil
				}
				tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tPREFIX\tSTATE\tREACHED AT\tENCRYPTION\tBACKUP")
				for _, p := range r.Computers {
					state := "offline"
					if p.Online {
						state = "online"
					} else if p.LastSeen != nil {
						state += ", last seen " + ago(*p.LastSeen)
					}
					at := orDefault(p.InUse, p.URL)
					if p.Relay != "" && (p.Via == "relay" || p.InUse == "") {
						at = "through " + p.Relay
					}
					if len(p.Pinned) > 0 {
						at += " (chosen: " + strings.Join(p.Pinned, ", ") + ")"
					}
					enc := "not encrypted"
					if p.Encrypted {
						enc = "encrypted"
					}
					if p.InUse == "" {
						enc = "-"
					}
					if p.Encryption != "" && p.Encryption != "auto" {
						enc += " (" + p.Encryption + ")"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, orDefault(p.Prefix, "-"), state, at, enc, orDefault(p.Backup, "none yet"))
				}
				return tw.Flush()
			}
		})
	case "remove":
		return linkRemove(rest, stdout, stderr)
	case "pin":
		return linkPin(rest, stdout, stderr)
	case "prefix":
		return linkPrefix(rest, stdout, stderr)
	case "encryption":
		return linkEncryption(rest, stdout, stderr)
	}
	return usage()
}

// splitPositional separates positional arguments from flags (and the values
// of the flags named in valueFlags), so flags may come anywhere.
func splitPositional(args []string, valueFlags ...string) (pos, flags []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		for _, v := range valueFlags {
			if name == v && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		}
	}
	return pos, flags
}

// findPeer resolves a computer by name or id.
func findPeer(r *statusReport, target string) (*linkedPeer, error) {
	for i, p := range r.Computers {
		if p.ID == target || strings.EqualFold(p.Name, target) {
			return &r.Computers[i], nil
		}
	}
	return nil, fmt.Errorf("no linked computer called %q (see `llbox link list`)", target)
}

// linkPrefix sets the prefix apps put before a model name to use a
// computer ("d" makes d:qwen3 run on it). A computer's own prefix, and a
// worker's, are set here; another computer's is set on that computer.
func linkPrefix(args []string, stdout, stderr io.Writer) int {
	pos, flags := splitPositional(args, "data-dir")
	return runConsole("link prefix", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		return func(c *console) error {
			if len(pos) != 2 {
				return errors.New("usage: llbox link prefix <computer> <prefix>   (use this computer's own name to change its prefix)")
			}
			r, err := c.status()
			if err != nil {
				return err
			}
			id, name := "", pos[0]
			if strings.EqualFold(name, r.Node) || name == r.NodeID {
				id, name = r.NodeID, r.Node
			} else {
				peer, err := findPeer(r, pos[0])
				if err != nil {
					return err
				}
				id, name = peer.ID, peer.Name
			}
			var out struct {
				Prefix string `json:"prefix"`
			}
			if err := c.do("PUT", "/mesh/peers/"+url.PathEscape(id)+"/prefix", map[string]any{"prefix": pos[1]}, &out); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Apps can now ask for %s:<model> to run a model on %s.\n", out.Prefix, name)
			return nil
		}
	})
}

func linkPin(args []string, stdout, stderr io.Writer) int {
	pos, flags := splitPositional(args, "data-dir")
	return runConsole("link pin", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		clear := fs.Bool("clear", false, "go back to the addresses the computer advertises itself")
		return func(c *console) error {
			if len(pos) == 0 || (*clear && len(pos) != 1) || (!*clear && len(pos) < 2) {
				return errors.New("usage: llbox link pin <computer> <address>...   or   llbox link pin <computer> --clear")
			}
			r, err := c.status()
			if err != nil {
				return err
			}
			peer, err := findPeer(r, pos[0])
			if err != nil {
				return err
			}
			addrs := pos[1:]
			if *clear {
				addrs = []string{}
			}
			var out struct {
				Addresses []string `json:"addresses"`
			}
			if err := c.do("PUT", "/mesh/peers/"+url.PathEscape(peer.ID)+"/addresses", map[string]any{"addresses": addrs}, &out); err != nil {
				return err
			}
			if len(out.Addresses) == 0 {
				fmt.Fprintf(stdout, "This computer will reach %s at the addresses %s advertises.\n", peer.Name, peer.Name)
			} else {
				fmt.Fprintf(stdout, "This computer will reach %s at: %s\n", peer.Name, strings.Join(out.Addresses, ", "))
			}
			return nil
		}
	})
}

// linkEncryption sets how this computer talks to a linked one
// (auto|always|off), or, with --this-computer, what it asks of connections
// from the internet (required|optional).
func linkEncryption(args []string, stdout, stderr io.Writer) int {
	pos, flags := splitPositional(args, "data-dir")
	return runConsole("link encryption", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		self := fs.Bool("this-computer", false, "set what this computer accepts from the internet (required or optional) instead of how it talks to one linked computer")
		yes := fs.Bool("yes", false, "don't ask for confirmation")
		return func(c *console) error {
			usage := errors.New("usage: llbox link encryption <computer> auto|always|off [--yes]   or   llbox link encryption --this-computer required|optional [--yes]")
			ask := func(q string) bool { return *yes || confirm(stdout, q) }
			var confirmed bool
			if *self {
				if len(pos) > 1 {
					return usage
				}
				if len(pos) == 0 {
					var out struct{ Mode string }
					if err := c.do("GET", "/mesh/encryption", nil, &out); err != nil {
						return err
					}
					if out.Mode == "optional" {
						fmt.Fprintln(stdout, "This computer accepts unencrypted connections from the internet (optional).")
					} else {
						fmt.Fprintln(stdout, "This computer only accepts encrypted connections from the internet (required).")
					}
					return nil
				}
				mode := pos[0]
				if mode != "required" && mode != "optional" {
					return usage
				}
				if mode == "optional" {
					if !ask("Anyone between these computers can read prompts and replies. Accept unencrypted connections from the internet?") {
						return errors.New("cancelled")
					}
					confirmed = true
				}
				if err := c.do("PUT", "/mesh/encryption", map[string]any{"mode": mode, "confirm": confirmed}, nil); err != nil {
					return err
				}
				if mode == "required" {
					fmt.Fprintln(stdout, "This computer now only accepts encrypted connections from the internet.")
				} else {
					fmt.Fprintln(stdout, "This computer now also accepts unencrypted connections from the internet.")
				}
				return nil
			}
			if len(pos) != 2 || (pos[1] != "auto" && pos[1] != "always" && pos[1] != "off") {
				return usage
			}
			r, err := c.status()
			if err != nil {
				return err
			}
			peer, err := findPeer(r, pos[0])
			if err != nil {
				return err
			}
			path := "/mesh/peers/" + url.PathEscape(peer.ID) + "/encryption"
			err = c.do("PUT", path, map[string]any{"mode": pos[1], "confirm": false}, nil)
			var ae *apiError
			if errors.As(err, &ae) && ae.Code == "confirm_needed" {
				if !ask(fmt.Sprintf("%s Turn encryption off for %s?", ae.Message, peer.Name)) {
					return errors.New("cancelled")
				}
				err = c.do("PUT", path, map[string]any{"mode": pos[1], "confirm": true}, nil)
			}
			if err != nil {
				return err
			}
			switch pos[1] {
			case "auto":
				fmt.Fprintf(stdout, "This computer will encrypt what it sends to %s whenever the path isn't already private (the internet).\n", peer.Name)
			case "always":
				fmt.Fprintf(stdout, "This computer will always encrypt what it sends to %s, even on your home network or VPN.\n", peer.Name)
			default:
				fmt.Fprintf(stdout, "This computer will not encrypt what it sends to %s. %s only accepts that on a private network unless you also set --this-computer optional there.\n", peer.Name, peer.Name)
			}
			return nil
		}
	})
}

// ---- addresses -------------------------------------------------------------

func cmdAddresses(args []string, stdout, stderr io.Writer) int {
	pos, flags := splitPositional(args, "data-dir")
	return runConsole("addresses", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		return func(c *console) error {
			if len(pos) == 0 {
				var out struct {
					Addresses []string `json:"addresses"`
				}
				if err := c.do("GET", "/mesh/addresses", nil, &out); err != nil {
					return err
				}
				if len(out.Addresses) == 0 {
					fmt.Fprintln(stdout, "No address set: other computers can't reach this one yet. Set one with `llbox addresses set <address>`.")
					return nil
				}
				fmt.Fprintln(stdout, "Other computers reach this one at (first is preferred):")
				for _, a := range out.Addresses {
					fmt.Fprintln(stdout, "  "+a)
				}
				return nil
			}
			var addrs []string
			switch pos[0] {
			case "set":
				addrs = pos[1:]
				if len(addrs) == 0 {
					return errors.New("usage: llbox addresses set <address>...   (for example: llbox addresses set 192.168.1.20 my-vpn-name)")
				}
			case "clear":
				addrs = []string{}
			default:
				return errors.New("usage: llbox addresses | llbox addresses set <address>... | llbox addresses clear")
			}
			var out struct {
				Addresses []string `json:"addresses"`
			}
			if err := c.do("PUT", "/mesh/addresses", map[string]any{"addresses": addrs}, &out); err != nil {
				return err
			}
			if len(out.Addresses) == 0 {
				fmt.Fprintln(stdout, "Addresses cleared.")
				return nil
			}
			fmt.Fprintln(stdout, "Other computers will reach this one at (first is preferred):")
			for _, a := range out.Addresses {
				fmt.Fprintln(stdout, "  "+a)
			}
			return nil
		}
	})
}

// invited is the answer to making a code.
type invited struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires_at"`
	Command string    `json:"command"`
	Name    string    `json:"name"`
	Worker  bool      `json:"worker"`
}

// printInvite asks for a code and shows the one line to run on the new machine.
func printInvite(c *console, stdout io.Writer, path string, req map[string]any, worker bool) error {
	var out invited
	if err := c.do("POST", path, req, &out); err != nil {
		return err
	}
	if out.Worker {
		fmt.Fprintln(stdout, "A worker gets the list of your computers and nothing else: no accounts, keys, settings or data. It can't call your computers, and it has no web interface or gateway.")
	} else {
		fmt.Fprintln(stdout, "The new computer will use your accounts, keys and settings.")
	}
	fmt.Fprintf(stdout, "\nOn the new machine (%s), run this one line (valid until %s, works once):\n\n    %s\n", orDefault(out.Name, "a new computer"), out.Expires.Local().Format("15:04"), orDefault(out.Command, "llbox join "+out.Code))
	return nil
}

// linkReplace makes a code for a computer that takes over from an offline one.
func linkReplace(args []string, stdout, stderr io.Writer) int {
	target, flags := splitFirstArg(args)
	return runConsole("link replace", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		without := fs.Bool("without-restore", false, "don't restore its backup: the new computer only takes over the name and prefix")
		yes := fs.Bool("yes", false, "don't ask for confirmation")
		return func(c *console) error {
			if target == "" && fs.NArg() == 1 {
				target = fs.Arg(0)
			}
			if target == "" || fs.NArg() > 1 {
				return errors.New("usage: llbox link replace <computer> [--without-restore] [--yes]")
			}
			r, err := c.status()
			if err != nil {
				return err
			}
			found, err := findPeer(r, target)
			if err != nil {
				return err
			}
			if found.Online {
				return fmt.Errorf("%s is still online. Remove it first, or wait until it is really gone", found.Name)
			}
			fmt.Fprintf(stdout, "Replacing %s:\n  - The new computer takes over its name (%s) and its model prefix.\n", found.Name, found.Name)
			if *without {
				fmt.Fprintln(stdout, "  - Nothing is restored: it starts empty.")
			} else {
				fmt.Fprintln(stdout, "  - Its settings are restored from the last backup: model settings, panel layouts, rules, its engines are installed again, and models download when they are needed.")
				fmt.Fprintln(stdout, "  - Passwords and tokens are never in a backup: you'll be told what to enter again.")
			}
			fmt.Fprintf(stdout, "  - %s can never come back with its old identity (it is removed as soon as the new computer joins).\n", found.Name)
			if !*yes && !confirm(stdout, "Make the code?") {
				return errors.New("cancelled")
			}
			return printInvite(c, stdout, "/mesh/peers/"+url.PathEscape(found.ID)+"/replace", map[string]any{"without_restore": *without}, found.Worker)
		}
	})
}

func linkJoin(args []string, stdout, stderr io.Writer) int {
	// Flags may follow the code: `link join <code> --yes`.
	code, flags := splitFirstArg(args)
	return runConsole("link join", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		yes := fs.Bool("yes", false, "don't ask for confirmation")
		return func(c *console) error {
			if code == "" && fs.NArg() == 1 {
				code = fs.Arg(0)
			}
			if code == "" || fs.NArg() > 1 {
				return errors.New("usage: llbox link join <code> [--yes]")
			}
			worker := mesh.CodeIsWorker(code)
			if worker {
				fmt.Fprintln(stdout, "This computer will join as a worker: it learns which computers are in the mesh and nothing more (no accounts, keys or settings), and keeps its own data.\nIt will have no web interface and no model address; you manage it from your own computers. Run `llbox status` to see it.")
			} else {
				fmt.Fprintln(stdout, "This computer will use the accounts, keys and settings of the computers you join. Its own accounts are replaced.\nYou'll sign in again with an account from the other computer.")
			}
			if !*yes && !confirm(stdout, "Join now?") {
				return errors.New("cancelled")
			}
			var res joinAnswer
			if err := c.do("POST", "/mesh/join", map[string]string{"code": strings.TrimSpace(code)}, &res); err != nil {
				return err
			}
			if worker {
				fmt.Fprintln(stdout, "Joined as a worker. Manage it from one of your own computers (Network in the web interface), or run `llbox status` here.")
			} else {
				fmt.Fprintln(stdout, "Joined. Open the web interface and sign in with an account from the other computer.")
			}
			if res.Replace != nil {
				fmt.Fprintf(stdout, "\nIt took over from %s: same name and model prefix (%s). Restart llbox here to use the old name.\n", res.Replace.Name, orDefault(res.Replace.Prefix, "none"))
				printRestore(stdout, &res)
			}
			return nil
		}
	})
}

func linkRemove(args []string, stdout, stderr io.Writer) int {
	target, flags := splitFirstArg(args)
	return runConsole("link remove", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		yes := fs.Bool("yes", false, "don't ask for confirmation")
		return func(c *console) error {
			if target == "" && fs.NArg() == 1 {
				target = fs.Arg(0)
			}
			if target == "" || fs.NArg() > 1 {
				return errors.New("usage: llbox link remove <computer> [--yes]")
			}
			r, err := c.status()
			if err != nil {
				return err
			}
			found, err := findPeer(r, target)
			if err != nil {
				return err
			}
			q := fmt.Sprintf("%s will stop being able to use or reach this computer. To link it again, reset it. Remove it?", found.Name)
			if !*yes && !confirm(stdout, q) {
				return errors.New("cancelled")
			}
			if err := c.do("DELETE", "/mesh/peers/"+url.PathEscape(found.ID), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Removed %s.\n", found.Name)
			return nil
		}
	})
}

// splitFirstArg takes a leading positional argument (not a flag) off args,
// so flags may come after it.
func splitFirstArg(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

// ---- ui --------------------------------------------------------------------------

func cmdUI(args []string, stdout, stderr io.Writer) int {
	mode, flags := splitFirstArg(args)
	return runConsole("ui", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		return func(c *console) error {
			if mode == "" && fs.NArg() == 1 {
				mode = fs.Arg(0)
			}
			if mode == "" {
				var ui struct{ Mode string }
				if err := c.do("GET", "/system/ui", nil, &ui); err != nil {
					return err
				}
				fmt.Fprintf(stdout, "Web interface: %s\n", uiModeWords[ui.Mode])
				return nil
			}
			if _, ok := uiModeWords[mode]; !ok || fs.NArg() > 1 {
				return errors.New("usage: llbox ui [on|local|off]")
			}
			if err := c.do("PUT", "/system/ui", map[string]string{"mode": mode}, nil); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Web interface: %s\n", uiModeWords[mode])
			return nil
		}
	})
}

// ---- hotswap ---------------------------------------------------------------------

func cmdHotswap(args []string, stdout, stderr io.Writer) int {
	return runConsole("hotswap", args, stderr, func(fs *flag.FlagSet) func(*console) error {
		return func(c *console) error {
			if fs.NArg() > 0 {
				return errors.New("usage: llbox hotswap [--data-dir DIR]")
			}
			var before struct {
				Node    string `json:"node"`
				Version string `json:"version"`
				Started string `json:"started"`
			}
			_ = c.do("GET", "/system/info", nil, &before)

			if err := c.do("POST", "/system/hotswap", nil, nil); err != nil {
				return err
			}

			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				time.Sleep(150 * time.Millisecond)
				var after struct {
					Node    string `json:"node"`
					Version string `json:"version"`
					Started string `json:"started"`
				}
				if err := c.do("GET", "/system/info", nil, &after); err == nil && after.Started != "" && after.Started != before.Started {
					fmt.Fprintf(stdout, "Hotswapped %s -> %s (running models preserved)\n", after.Node, after.Version)
					return nil
				}
			}
			return errors.New("hotswap triggered, but llbox did not answer on the control socket within 15s")
		}
	})
}

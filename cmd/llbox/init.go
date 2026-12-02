package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/amenyxia/llbox/internal/cli/prompt"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/features"
	"github.com/amenyxia/llbox/internal/fsperm"
	"github.com/amenyxia/llbox/internal/netaddr"
	"github.com/amenyxia/llbox/internal/node"
	"github.com/amenyxia/llbox/internal/paths"
)

// initOptions are the answers to `llbox init`, from flags or prompts.
type initOptions struct {
	Name     string
	Worker   bool   // a worker for the user's own computers (e.g. a rented server): no web interface, no accounts
	Address  string // what other computers use: IP, host or URL, comma-separated, preferred first
	Listen   string // listen.llbox
	UI       string
	Advanced bool
	Yes      bool
	Features string // basic | advanced: which optional features show (DESIGN §16)

	// Advanced-only; nil/"" means "leave as is".
	Gateway        string
	TrustedProxies *[]string
	PublicURL      string
	ModelsDir      string
}

func stdinIsTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("init", stderr)
	dataDir := dataDirFlag(fs)
	var o initOptions
	fs.StringVar(&o.Name, "name", "", "this computer's name")
	fs.BoolVar(&o.Worker, "worker", false, "set this machine up as a worker for your own computers (no web interface); you link it with `llbox link join`")
	fs.StringVar(&o.Address, "address", "", "the address other computers use to reach this one (IP, host name or URL); several, preferred first, separated by commas")
	fs.StringVar(&o.Listen, "listen", "", "address:port the web interface listens on (default 127.0.0.1:8470, or the --address IP)")
	fs.StringVar(&o.UI, "ui", "", "web interface: on, local (this computer only) or off")
	fs.BoolVar(&o.Advanced, "advanced", false, "also ask about ports, trusted proxies, public address and the models folder")
	fs.StringVar(&o.Features, "features", "", "basic (default) or advanced: show the optional features (costs, limits, linking, ...) in the web interface")
	fs.BoolVar(&o.Yes, "yes", false, "don't ask for confirmation")
	gateway := fs.String("gateway", "", "address:port for the model gateway (advanced)")
	proxies := fs.String("trusted-proxies", "", "comma-separated proxy addresses whose X-Forwarded headers are trusted (advanced)")
	fs.StringVar(&o.PublicURL, "public-url", "", "public https address of the web interface (advanced)")
	fs.StringVar(&o.ModelsDir, "models-dir", "", "models folder (advanced)")
	if fs.Parse(args) != nil {
		return 2
	}
	o.Gateway = *gateway
	if *proxies != "" {
		list := splitList(*proxies)
		o.TrustedProxies = &list
	}
	interactive := stdinIsTerminal()
	if err := runInit(os.Stdin, stdout, interactive, dataDir(), o); err != nil {
		fmt.Fprintln(stderr, "llbox init:", err)
		return 1
	}
	return 0
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// change is one planned edit of config.yaml, with its before and after.
type change struct {
	edit     config.Edit
	label    string
	old, new string
}

// runInit gathers the answers (prompting only when interactive), shows what
// will change, and writes config.yaml with comments kept.
func runInit(in io.Reader, out io.Writer, interactive bool, dataDir string, o initOptions) error {
	l := paths.In(dataDir)
	cur, err := config.Load(l.Config)
	if err != nil {
		return err
	}
	p := prompt.New(in, out)
	ask := func(question, def string) (string, error) {
		if !interactive {
			return def, nil
		}
		return p.Ask(question, def)
	}

	// Own computer or worker. A worker never gets a web interface, accounts
	// or a setup code: it is managed from the computers that link it.
	if !o.Worker && interactive && o.UI == "" && o.Address == "" {
		i, err := p.Choose("Is this one of your own computers, or a worker for them (e.g. a rented server)?", []string{
			"One of my own computers",
			"A worker: a machine I don't fully trust, managed from my own computers",
		}, 0)
		if err != nil {
			return err
		}
		o.Worker = i == 1
	}
	if o.Worker && o.UI != "" && o.UI != config.UIOff {
		return errors.New("a worker has no web interface; leave out --ui")
	}

	// Name.
	name := o.Name
	if name == "" {
		if name, err = ask("What should this computer be called?", cur.Node.Name); err != nil {
			return err
		}
	}

	// Optional features: a worker has no web interface, so it isn't asked.
	feat := strings.ToLower(o.Features)
	if feat != "" && feat != "basic" && feat != "advanced" {
		return fmt.Errorf("--features %q: want basic or advanced", o.Features)
	}
	if o.Worker {
		feat = ""
	} else if feat == "" && interactive {
		i, err := p.Choose("Just the basics, or show advanced features too? (you can change this later in Settings → Features)", []string{
			"Just the basics",
			"Show advanced features too (costs, limits, linking computers, …)",
		}, 0)
		if err != nil {
			return err
		}
		feat = []string{"basic", "advanced"}[i]
	}

	// Port of the llbox listen address, used when we choose the IP.
	_, port, _ := net.SplitHostPort(cur.Listen.Llbox)
	if o.Listen != "" {
		_, port, _ = net.SplitHostPort(o.Listen)
	}
	if port == "" {
		port = "8470"
	}

	// Addresses for other computers.
	address, listen := o.Address, o.Listen
	var extra []string
	if address == "" && interactive {
		link := o.Worker // a worker is always reached by the computers that link it
		var err error
		if !link {
			if link, err = p.Confirm("Will other computers link to this one?", cur.MeshURL() != ""); err != nil {
				return err
			}
		}
		if link {
			if address, listen, extra, err = chooseAddress(p, port, listen); err != nil {
				return err
			}
		}
	}
	var meshAddrs []string
	if address != "" {
		for _, a := range append(splitList(address), extra...) {
			v, err := netaddr.Normalize(a, port)
			if err != nil {
				return err
			}
			meshAddrs = append(meshAddrs, v)
		}
		if len(meshAddrs) > config.MaxMeshAddresses {
			return fmt.Errorf("at most %d addresses", config.MaxMeshAddresses)
		}
		if listen == "" {
			listen = netaddr.ListenFor(meshAddrs[0], port)
		}
	}
	meshURL := ""
	if len(meshAddrs) > 0 {
		meshURL = meshAddrs[0]
	}

	// Web interface.
	mode := o.UI
	if o.Worker {
		mode = config.UIOff
	} else if mode == "" {
		mode = cur.UI.Mode
		if interactive {
			if mode, err = chooseUI(p, cur.UI.Mode, meshURL != "" || cur.MeshURL() != ""); err != nil {
				return err
			}
		}
	}
	if !config.ValidUIMode(mode) {
		return fmt.Errorf("--ui %q: want on, local or off", mode)
	}

	var changes []change
	add := func(label string, path []string, old, val string) {
		if val != "" && val != old {
			changes = append(changes, change{config.Edit{Path: path, Value: val}, label, old, val})
		}
	}
	add("Computer name", []string{"node", "name"}, cur.Node.Name, name)
	if len(meshAddrs) > 0 && strings.Join(meshAddrs, ", ") != strings.Join(cur.MeshAddresses(), ", ") {
		changes = append(changes, change{
			config.Edit{Path: []string{"mesh", "addresses"}, Value: meshAddrs},
			"Addresses other computers use", strings.Join(cur.MeshAddresses(), ", "), strings.Join(meshAddrs, ", "),
		})
		if cur.Mesh.URL != "" { // the older single address would be shadowed
			changes = append(changes, change{config.Edit{Path: []string{"mesh", "url"}, Value: ""}, "Older single address", cur.Mesh.URL, "(removed)"})
		}
	}
	add("Web interface listens on", []string{"listen", "llbox"}, cur.Listen.Llbox, listen)
	add("Web interface", []string{"ui", "mode"}, cur.UI.Mode, mode)

	// Advanced.
	if interactive && o.Advanced {
		if o.Gateway == "" {
			if o.Gateway, err = p.Ask("Model gateway listens on", cur.Listen.Gateway); err != nil {
				return err
			}
		}
		if o.Listen == "" && listen == "" {
			v, err := p.Ask("Web interface listens on", cur.Listen.Llbox)
			if err != nil {
				return err
			}
			add("Web interface listens on", []string{"listen", "llbox"}, cur.Listen.Llbox, v)
		}
		if o.TrustedProxies == nil {
			v, err := p.Ask("Trusted reverse proxies (comma-separated, empty for none)", strings.Join(cur.Network.TrustedProxies, ","))
			if err != nil {
				return err
			}
			list := splitList(v)
			o.TrustedProxies = &list
		}
		if o.PublicURL == "" {
			if o.PublicURL, err = p.Ask("Public https address, if you use one (empty for none)", cur.Network.PublicURL); err != nil {
				return err
			}
		}
		if o.ModelsDir == "" {
			if o.ModelsDir, err = p.Ask("Models folder (relative paths are inside the data folder)", orDefault(cur.Models.Dir, "models")); err != nil {
				return err
			}
		}
	}
	add("Model gateway listens on", []string{"listen", "gateway"}, cur.Listen.Gateway, o.Gateway)
	add("Public address", []string{"network", "public_url"}, cur.Network.PublicURL, o.PublicURL)
	if o.ModelsDir != orDefault(cur.Models.Dir, "models") {
		add("Models folder", []string{"models", "dir"}, cur.Models.Dir, o.ModelsDir)
	}
	if o.TrustedProxies != nil && strings.Join(*o.TrustedProxies, ",") != strings.Join(cur.Network.TrustedProxies, ",") {
		changes = append(changes, change{
			config.Edit{Path: []string{"network", "trusted_proxies"}, Value: *o.TrustedProxies},
			"Trusted proxies", strings.Join(cur.Network.TrustedProxies, ", "), strings.Join(*o.TrustedProxies, ", "),
		})
	}

	if len(changes) == 0 {
		applyFeatures(out, dataDir, l, feat)
		fmt.Fprintln(out, "Nothing to change.")
		if o.Worker {
			workerNextSteps(out)
		}
		return nil
	}
	fmt.Fprintf(out, "\nThis will change %s:\n", l.Config)
	for _, c := range changes {
		old := c.old
		if old == "" {
			old = "(not set)"
		}
		fmt.Fprintf(out, "  %-30s %s -> %s\n", c.label+":", old, c.new)
	}
	if meshURL != "" && strings.HasPrefix(meshURL, "http://") && listen == "" {
		fmt.Fprintf(out, "  Note: the web interface still listens on %s; make sure other computers can reach it there.\n", cur.Listen.Llbox)
	}
	if interactive && !o.Yes {
		ok, err := p.Confirm("\nWrite these changes?", true)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("cancelled; nothing was changed")
		}
	}

	if err := fsperm.SecureDir(l.Dir); err != nil {
		return err
	}
	edits := make([]config.Edit, len(changes))
	for i, c := range changes {
		edits[i] = c.edit
	}
	if err := config.SetMany(l.Config, edits...); err != nil {
		return err
	}
	fmt.Fprintln(out, "Saved.")
	applyFeatures(out, dataDir, l, feat)
	if o.Worker {
		workerNextSteps(out)
	} else {
		memberNextSteps(out)
	}

	// A running node: the web access mode applies at once; the rest needs a restart.
	c := newConsole(dataDir)
	var ui struct{ Mode string }
	if c.do("GET", "/system/ui", nil, &ui) != nil {
		return nil // not running: it reads the file when it starts
	}
	restart, meshApplied := false, false
	for _, ch := range changes {
		switch {
		case ch.edit.Path[0] == "ui":
			if err := c.do("PUT", "/system/ui", map[string]string{"mode": mode}, nil); err != nil {
				fmt.Fprintln(out, "Couldn't apply the web interface change to the running node:", err)
			}
		case ch.edit.Path[0] == "mesh" && len(meshAddrs) > 0:
			if !meshApplied {
				meshApplied = true
				if err := c.do("PUT", "/mesh/addresses", map[string]any{"addresses": meshAddrs}, nil); err != nil {
					fmt.Fprintln(out, "Couldn't apply the new addresses to the running node:", err)
					restart = true
				}
			}
		default:
			restart = true
		}
	}
	if restart {
		fmt.Fprintln(out, "llbox is running: restart it for the other changes to take effect.")
	}
	return nil
}

// applyFeatures turns the chosen set of optional features on or off: through
// the running node, or, when none runs, into its database, which the node
// publishes to the group when it starts.
func applyFeatures(out io.Writer, dataDir string, l paths.Layout, feat string) {
	if feat == "" {
		return
	}
	advanced := feat == "advanced"
	c := newConsole(dataDir)
	var setup struct {
		Needed bool `json:"needed"`
	}
	if c.do("GET", "/setup", nil, &setup) == nil {
		var err error
		if setup.Needed {
			err = c.do("PUT", "/setup/features", map[string]string{"features": feat}, nil)
		} else if owner, oerr := c.ownerName(); oerr != nil {
			err = oerr
		} else {
			all := map[string]bool{}
			for _, f := range features.All {
				all[f.Name] = advanced
			}
			err = c.do("PUT", "/settings/features/accounts/"+url.PathEscape(owner), map[string]any{"features": all}, nil)
		}
		if err != nil {
			fmt.Fprintln(out, "Couldn't change the optional features on the running node:", err)
		}
		return
	}
	if err := node.StoreFeaturesOffline(context.Background(), l.Database, advanced); err != nil {
		fmt.Fprintln(out, "Couldn't save the optional features:", err)
	}
}

func workerNextSteps(out io.Writer) {
	fmt.Fprint(out, `
This computer is set up as a worker. Next:
  1. On one of your own computers, run:   llbox link invite --worker
  2. Here, run the line it prints:         llbox join <code>
     (if llbox is already running here:    llbox link join <code>)

A worker gets the list of your computers and nothing else: no accounts, no keys, no web interface.
`)
}

// memberNextSteps is what to do to link more computers.
func memberNextSteps(out io.Writer) {
	fmt.Fprint(out, `
To add another computer (or a worker, like a rented server), make a line on this one:
  llbox link invite            (or the web interface: Network -> Link a computer)
and run it on the new machine:  llbox join <code>
Computers keep a backup of each other's settings, so a dead one can be replaced: llbox link replace <computer>.
`)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// chooseAddress offers this computer's private (home network or VPN)
// addresses, or lets the user type one, then asks for further addresses
// (a VPN, a public one). It returns the first address, the listen address
// to use ("" = leave as is) and the extra addresses.
func chooseAddress(p *prompt.P, port, listen string) (address, listenOut string, extra []string, err error) {
	addrs := netaddr.PrivateAddrs()
	opts := make([]string, 0, len(addrs)+1)
	for _, a := range addrs {
		opts = append(opts, a.String())
	}
	opts = append(opts, "Type an address or host name")
	i, err := p.Choose("Which address should other computers use to reach this one?", opts, 0)
	if err != nil {
		return "", "", nil, err
	}
	if i < len(addrs) {
		address = addrs[i].String()
	} else if address, err = p.Ask("Address (IP, host name or URL)", ""); err != nil || address == "" {
		if err == nil {
			err = errors.New("no address given")
		}
		return "", "", nil, err
	}
	for len(extra) < config.MaxMeshAddresses-1 {
		more, err := p.Ask("Another address other computers can try if that one doesn't work, e.g. over a VPN (empty to finish)", "")
		if err != nil {
			return "", "", nil, err
		}
		if more == "" {
			break
		}
		extra = append(extra, more)
	}
	if listen != "" {
		return address, listen, extra, nil
	}
	if ip, perr := netip.ParseAddr(netaddr.HostOf(address)); perr == nil {
		j, err := p.Choose("Where should llbox accept connections?", []string{
			"Only on " + ip.String() + " (recommended)",
			"On every address of this computer",
		}, 0)
		if err != nil {
			return "", "", nil, err
		}
		if j == 1 {
			return address, net.JoinHostPort("0.0.0.0", port), extra, nil
		}
	}
	return address, "", extra, nil
}

func chooseUI(p *prompt.P, cur string, linking bool) (string, error) {
	modes := []string{config.UIOn, config.UILocal, config.UIOff}
	def := 0
	for i, m := range modes {
		if m == cur {
			def = i
		}
	}
	i, err := p.Choose("Who can open the web interface?", []string{
		"on: anyone who can reach this address sees the sign-in page",
		"local: only from this computer",
		"off: manage it from another linked computer, or from this console",
	}, def)
	if err != nil {
		return "", err
	}
	return modes[i], nil
}

// offerInit is used by `llbox install`: when no config.yaml exists yet and
// we're on a terminal, offer to run the setup first.
func offerInit(stdout io.Writer, dataDir string) {
	if !stdinIsTerminal() || exists(paths.In(dataDir).Config) {
		return
	}
	p := prompt.New(os.Stdin, stdout)
	ok, err := p.Confirm("No settings file yet. Set up this computer now (name, address for other computers, web access)?", true)
	if err != nil || !ok {
		return
	}
	if err := runInit(os.Stdin, stdout, true, dataDir, initOptions{}); err != nil {
		fmt.Fprintln(stdout, "Setup skipped:", err)
	}
}

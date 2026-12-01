package main

import (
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
	"github.com/amenyxia/llbox/internal/fsperm"
	"github.com/amenyxia/llbox/internal/paths"
)

// initOptions are the answers to `llbox init`, from flags or prompts.
type initOptions struct {
	Name     string
	Address  string // what other computers use: IP, host or URL
	Listen   string // listen.llbox
	UI       string
	Advanced bool
	Yes      bool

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
	fs.StringVar(&o.Address, "address", "", "the address other computers use to reach this one (IP, host name or URL)")
	fs.StringVar(&o.Listen, "listen", "", "address:port the web interface listens on (default 127.0.0.1:8470, or the --address IP)")
	fs.StringVar(&o.UI, "ui", "", "web interface: on, local (this computer only) or off")
	fs.BoolVar(&o.Advanced, "advanced", false, "also ask about ports, trusted proxies, public address and the models folder")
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

	// Name.
	name := o.Name
	if name == "" {
		if name, err = ask("What should this computer be called?", cur.Node.Name); err != nil {
			return err
		}
	}

	// Port of the llbox listen address, used when we choose the IP.
	_, port, _ := net.SplitHostPort(cur.Listen.Llbox)
	if o.Listen != "" {
		_, port, _ = net.SplitHostPort(o.Listen)
	}
	if port == "" {
		port = "8470"
	}

	// Address for other computers.
	address, listen := o.Address, o.Listen
	if address == "" && interactive {
		link, err := p.Confirm("Will other computers link to this one?", cur.MeshURL() != "")
		if err != nil {
			return err
		}
		if link {
			if address, listen, err = chooseAddress(p, port, listen); err != nil {
				return err
			}
		}
	}
	var meshURL string
	if address != "" {
		if meshURL, err = normalizeAddress(address, port); err != nil {
			return err
		}
		if listen == "" {
			listen = listenFor(meshURL, port)
		}
	}

	// Web interface.
	mode := o.UI
	if mode == "" {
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
	add("Address other computers use", []string{"mesh", "url"}, cur.Mesh.URL, meshURL)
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
		fmt.Fprintln(out, "Nothing to change.")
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

	// A running node: the web access mode applies at once; the rest needs a restart.
	c := newConsole(dataDir)
	var ui struct{ Mode string }
	if c.do("GET", "/system/ui", nil, &ui) != nil {
		return nil // not running: it reads the file when it starts
	}
	restart := false
	for _, ch := range changes {
		if ch.edit.Path[0] == "ui" {
			if err := c.do("PUT", "/system/ui", map[string]string{"mode": mode}, nil); err != nil {
				fmt.Fprintln(out, "Couldn't apply the web interface change to the running node:", err)
			}
		} else {
			restart = true
		}
	}
	if restart {
		fmt.Fprintln(out, "llbox is running: restart it for the other changes to take effect.")
	}
	return nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// chooseAddress offers this computer's private (home network or VPN)
// addresses, or lets the user type one. It returns the address and the
// listen address to use ("" = leave as is).
func chooseAddress(p *prompt.P, port, listen string) (address, listenOut string, err error) {
	addrs := privateAddrs()
	opts := make([]string, 0, len(addrs)+1)
	for _, a := range addrs {
		opts = append(opts, a.String())
	}
	opts = append(opts, "Type an address or host name")
	i, err := p.Choose("Which address should other computers use to reach this one?", opts, 0)
	if err != nil {
		return "", "", err
	}
	if i < len(addrs) {
		address = addrs[i].String()
	} else if address, err = p.Ask("Address (IP, host name or URL)", ""); err != nil || address == "" {
		if err == nil {
			err = errors.New("no address given")
		}
		return "", "", err
	}
	if listen != "" {
		return address, listen, nil
	}
	if ip, perr := netip.ParseAddr(hostOf(address)); perr == nil {
		j, err := p.Choose("Where should llbox accept connections?", []string{
			"Only on " + ip.String() + " (recommended)",
			"On every address of this computer",
		}, 0)
		if err != nil {
			return "", "", err
		}
		if j == 1 {
			return address, net.JoinHostPort("0.0.0.0", port), nil
		}
	}
	return address, "", nil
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

// hostOf returns the host part of an IP, host name, host:port or URL.
func hostOf(s string) string {
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			return u.Hostname()
		}
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return strings.Trim(s, "[]")
}

// normalizeAddress turns an IP, host name, host:port or URL into an origin
// like http://host:port. A bare host gets the llbox port; a URL is kept as
// given (so https://llbox.example.com works).
func normalizeAddress(s, port string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty address")
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "", fmt.Errorf("address %q: want something like http://10.0.0.5:8470", s)
		}
		return strings.TrimRight(s, "/"), nil
	}
	host, p, err := net.SplitHostPort(s)
	if err != nil {
		host, p = strings.Trim(s, "[]"), port
	}
	if host == "" || strings.ContainsAny(host, "/ ") {
		return "", fmt.Errorf("address %q: want an IP address or host name", s)
	}
	return "http://" + net.JoinHostPort(host, p), nil
}

// listenFor picks the listen address that makes meshURL reachable: the IP
// itself when the address is an IP; otherwise nil (a host name or a proxy
// URL is the user's own setup, so the listen address stays as it is).
func listenFor(meshURL, port string) string {
	u, err := url.Parse(meshURL)
	if err != nil {
		return ""
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		return ""
	}
	if u.Port() != "" {
		port = u.Port()
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// privateAddrs lists this computer's home-network and VPN addresses.
func privateAddrs() []netip.Addr {
	var out []netip.Addr
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10") // Tailscale and similar
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if ip.Is4() && (ip.IsPrivate() || cgnat.Contains(ip)) {
				out = append(out, ip)
			}
		}
	}
	return out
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

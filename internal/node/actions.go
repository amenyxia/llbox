package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/amenyxia/llbox/internal/action"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/loader"
)

// sudoApprovalKey is the settings key recording that an install's recipe
// may run sudo in actions (DESIGN §12.6: explicit approval per install).
func sudoApprovalKey(installID string) string { return "actions.sudo." + installID }

// actionHost implements action.Host for one install (and, when running, one
// of its instances).
type actionHost struct {
	n          *Node
	installID  string
	instanceID string // "" when nothing is running
	port       int
}

// newActionHost builds the host for an action run.
func (n *Node) newActionHost(installID, instanceID string) action.Host {
	h := &actionHost{n: n, installID: installID, instanceID: instanceID}
	if instanceID != "" {
		if x, err := n.engines.Get(instanceID); err == nil {
			h.port = x.Port
		}
	}
	return h
}

// AllowURL lets http steps reach only their own instance's port on loopback.
func (h *actionHost) AllowURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("only http(s) URLs are allowed, not %q", u.Scheme)
	}
	if h.port == 0 {
		return errors.New("this action talks to the running engine; start it first")
	}
	host, port := u.Hostname(), u.Port()
	ip := net.ParseIP(host)
	loopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if !loopback || port != strconv.Itoa(h.port) {
		return fmt.Errorf("actions may only call their own instance (127.0.0.1:%d), not %s", h.port, u.Host)
	}
	return nil
}

// AllowExec refuses privilege escalation unless the owner approved it for
// this install. Inspects argv[0] as well as wrapper arguments and shell
// command strings so wrappers like ["env", "sudo", ...] or ["sh", "-c", "sudo ..."]
// cannot bypass the approval gate.
func (h *actionHost) AllowExec(argv []string) error {
	if len(argv) == 0 {
		return errors.New("empty command")
	}
	if elev := findElevatedCommand(argv); elev != "" {
		v, err := h.n.db.Setting(context.Background(), sudoApprovalKey(h.installID))
		if err != nil {
			return err
		}
		if v != "1" {
			return fmt.Errorf("this action uses %s; an owner must approve elevated commands for %s first", elev, h.installID)
		}
	}
	return nil
}

func findElevatedCommand(argv []string) string {
	isElev := func(tok string) string {
		base := strings.ToLower(tok)
		if i := strings.LastIndexAny(base, `/\`); i >= 0 {
			base = base[i+1:]
		}
		switch strings.TrimSuffix(base, ".exe") {
		case "sudo", "doas", "pkexec", "su", "runas":
			return base
		}
		return ""
	}
	for _, a := range argv {
		if e := isElev(a); e != "" {
			return e
		}
		for _, w := range strings.FieldsFunc(a, func(r rune) bool { return strings.ContainsRune(" \t\r\n;&|()`$", r) }) {
			if e := isElev(w); e != "" {
				return e
			}
		}
	}
	return ""
}

// Builtin performs llbox operations on behalf of an action.
func (h *actionHost) Builtin(ctx context.Context, b action.Builtin) (string, error) {
	n := h.n
	target := h.instanceID
	modelID := b.Args["model"]
	if modelID == "" && target != "" {
		if x, err := n.engines.Get(target); err == nil && x.Model != nil {
			modelID = x.Model.ID
		}
	}
	load := func() (string, error) {
		var job *loader.Job
		var err error
		if modelID != "" {
			job, err = n.loader.PrepareModel(ctx, modelID, loader.Options{Profile: b.Args["profile"], Download: true})
		} else {
			job, err = n.loader.PrepareInstall(ctx, h.installID, engine.StartRequest{}, false)
		}
		if err != nil {
			return "", err
		}
		plan, _, err := n.loader.Ensure(ctx, job)
		if err != nil {
			return "", err
		}
		return plan.Summary, nil
	}
	switch b.Name {
	case "load":
		return load()
	case "unload", "stop":
		if target == "" {
			return "Nothing is running.", nil
		}
		if err := n.engines.Stop(ctx, target); err != nil {
			return "", err
		}
		return "Stopped " + target + ".", nil
	case "free":
		if target == "" {
			return "Nothing is running.", nil
		}
		if err := n.engines.Evict(ctx, target, "free"); err != nil {
			return "", err
		}
		return "Freed " + target + ".", nil
	case "restart":
		if target != "" {
			if err := n.engines.Stop(ctx, target); err != nil {
				return "", err
			}
		}
		return load()
	case "profile.set":
		if err := n.models.SetActiveProfile(ctx, h.installID, b.Args["profile"]); err != nil {
			return "", err
		}
		if b.Args["profile"] == "" {
			return "Profile cleared.", nil
		}
		return "Profile set to " + b.Args["profile"] + ". It applies the next time a model loads.", nil
	}
	return "", fmt.Errorf("unknown builtin %q", b.Name)
}

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/features"
)

// ---- features ---------------------------------------------------------------------

type featureRow struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	InUse       bool   `json:"in_use"`
	Reason      string `json:"reason"`
	Effective   bool   `json:"effective"`
}

// ownerName is the username of the owner account (the oldest one).
func (c *console) ownerName() (string, error) {
	var out struct {
		Accounts []struct {
			Username  string `json:"username"`
			Role      string `json:"role"`
			CreatedAt string `json:"created_at"`
		} `json:"accounts"`
	}
	if err := c.do("GET", "/accounts", nil, &out); err != nil {
		return "", err
	}
	best := ""
	for _, a := range out.Accounts {
		if a.Role == "owner" && (best == "" || a.Username < best) {
			best = a.Username
		}
	}
	if best == "" {
		return "", errors.New("there is no owner account yet: create it on the setup page first")
	}
	return best, nil
}

// cmdFeatures shows or changes one account's optional features (the owner's
// unless --account says otherwise): they only decide what that person sees.
func cmdFeatures(args []string, stdout, stderr io.Writer) int {
	pos, flags := splitPositional(args, "data-dir", "account")
	return runConsole("features", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		account := fs.String("account", "", "whose features (default: the owner account)")
		return func(c *console) error {
			if len(pos) != 0 && len(pos) != 2 {
				return errors.New("usage: llbox features [--account NAME] [<name> on|off]")
			}
			who := *account
			if who == "" {
				var err error
				if who, err = c.ownerName(); err != nil {
					return err
				}
			}
			path := "/settings/features/accounts/" + url.PathEscape(who)
			if len(pos) == 2 {
				if !features.Valid(pos[0]) {
					return fmt.Errorf("unknown feature %q (one of: %s)", pos[0], strings.Join(features.Names(), ", "))
				}
				var on bool
				switch strings.ToLower(pos[1]) {
				case "on":
					on = true
				case "off":
				default:
					return errors.New("usage: llbox features [--account NAME] <name> on|off")
				}
				if err := c.do("PUT", path, map[string]any{"features": map[string]bool{pos[0]: on}}, nil); err != nil {
					return err
				}
			}
			var set struct {
				Features map[string]bool `json:"features"`
			}
			if err := c.do("GET", path, nil, &set); err != nil {
				return err
			}
			var inUse struct {
				Features []featureRow `json:"features"`
			}
			// What the node says is in use shows next to the switches.
			_ = c.do("GET", "/settings/features", nil, &inUse)
			reason := map[string]string{}
			for _, f := range inUse.Features {
				if f.InUse {
					reason[f.Name] = f.Reason
				}
			}
			fmt.Fprintf(stdout, "Features for %s:\n", who)
			for _, f := range features.All {
				state := "off"
				if set.Features[f.Name] {
					state = "on"
				}
				if r, ok := reason[f.Name]; ok {
					state += " (in use: " + r + ")"
					if !set.Features[f.Name] {
						state = "on (in use: " + r + ")"
					}
				}
				fmt.Fprintf(stdout, "  %-10s %s\n", f.Name, state)
			}
			return nil
		}
	})
}

// ---- cost -------------------------------------------------------------------------

func cmdCost(args []string, stdout, stderr io.Writer) int {
	pos, flags := splitPositional(args, "data-dir", "watts", "idle-watts", "kwh")
	return runConsole("cost", flags, stderr, func(fs *flag.FlagSet) func(*console) error {
		watts := fs.Float64("watts", 0, "own hardware: watts drawn while working")
		idle := fs.Float64("idle-watts", 0, "own hardware: watts drawn while idle (optional)")
		kwh := fs.Float64("kwh", 0, "own hardware: electricity price per kWh")
		clearIt := fs.Bool("clear", false, "remove the hourly cost")
		return func(c *console) error {
			const usage = "usage: llbox cost <computer> <amount>/h | --watts N --kwh P [--idle-watts N] | --clear"
			if len(pos) == 0 || len(pos) > 2 {
				return errors.New(usage)
			}
			var h *costs.Hourly
			switch {
			case *clearIt:
			case len(pos) == 2:
				amount := strings.TrimSuffix(strings.TrimSuffix(pos[1], "/h"), "/hr")
				v, err := strconv.ParseFloat(amount, 64)
				if err != nil || v < 0 || amount == pos[1] {
					return errors.New(usage)
				}
				h = &costs.Hourly{Kind: costs.KindRent, PerHour: v}
			case *watts > 0 || *kwh > 0:
				h = &costs.Hourly{Kind: costs.KindOwn, WattsBusy: *watts, WattsIdle: *idle, KWhPrice: *kwh}
			default:
				return errors.New(usage)
			}
			r, err := c.status()
			if err != nil {
				return err
			}
			id, name := r.NodeID, r.Node
			if !strings.EqualFold(pos[0], r.Node) && pos[0] != r.NodeID {
				peer, err := findPeer(r, pos[0])
				if err != nil {
					return err
				}
				id, name = peer.ID, peer.Name
			}
			body := any(map[string]any{})
			if h != nil {
				body = h
			}
			if err := c.do("PUT", "/costs/computers/"+url.PathEscape(id)+"/hourly", body, nil); err != nil {
				return err
			}
			switch {
			case h == nil:
				fmt.Fprintf(stdout, "Removed the hourly cost of %s.\n", name)
			case h.Kind == costs.KindRent:
				fmt.Fprintf(stdout, "%s costs %s per hour.\n", name, strconv.FormatFloat(h.PerHour, 'f', -1, 64))
			default:
				fmt.Fprintf(stdout, "%s costs about %s per hour of work (%g W at %g per kWh).\n", name,
					strconv.FormatFloat(h.Busy(), 'f', -1, 64), h.WattsBusy, h.KWhPrice)
			}
			return nil
		}
	})
}

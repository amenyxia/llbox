package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/sched"
	"github.com/amenyxia/llbox/internal/usage"
)

// schedPolicyKey is the settings key holding the scheduling policy YAML.
const schedPolicyKey = "sched.policy"

func (n *Node) openScheduler(ctx context.Context) error {
	src, err := n.db.Setting(ctx, schedPolicyKey)
	if err != nil {
		return err
	}
	p, err := sched.ParsePolicy([]byte(src))
	if err != nil {
		// A policy that no longer validates (e.g. after an upgrade) must not
		// keep the node from starting; run without it and say so.
		n.Log.Error("scheduling policy is invalid; using an empty policy until it's fixed", "err", err)
		p = &sched.Policy{}
	}
	n.sched = sched.New(sched.Options{
		Engine:   n.engines,
		Capacity: func(ctx context.Context) sched.Resources { return sched.Capacity(n.facts.Get(ctx)) },
		Claims: func(ctx context.Context, x *engine.Instance) sched.Resources {
			if x.Model == nil {
				return nil
			}
			return n.loader.Claims(ctx, x.Model.ID)
		},
		// Let in-flight requests finish before evicting (bounded: websockets
		// and long streams would otherwise block a switch forever).
		Drain: func(ctx context.Context, id string) error {
			if n.gw == nil {
				return nil
			}
			return n.gw.Drain(ctx, id, time.Minute)
		},
		InFlight: func(id string) int {
			if n.gw == nil {
				return 0
			}
			return n.gw.InFlight(id)
		},
		Events: n.events,
		Log:    n.Log,
	}, p)
	return nil
}

// saveSchedPolicy validates, stores and applies a policy document.
func (n *Node) saveSchedPolicy(ctx context.Context, src []byte) (*sched.Policy, error) {
	p, err := sched.ParsePolicy(src)
	if err != nil {
		return nil, err
	}
	if err := n.db.SetSetting(ctx, schedPolicyKey, string(src)); err != nil {
		return nil, fmt.Errorf("save policy: %w", err)
	}
	n.sched.SetPolicy(p)
	return p, nil
}

// Pricing is kept one replicated setting per computer, "pricing.<node id>"
// (that computer's hourly cost and model prices), so two people saving two
// computers at the same time never overwrite each other. The first versions
// kept one setting for everything, pricingKey; it is split up once at start
// and removed.
const (
	pricingPrefix = "pricing."
	pricingKey    = "gateway.pricing"
)

// parsePricing reads the old single pricing setting. The first versions kept
// one map of model patterns for the whole group; legacy is set for that shape.
func parsePricing(src string) (p usage.Pricing, legacy usage.ModelPrices, err error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(src), &top); err != nil {
		return p, nil, err
	}
	for k := range top {
		if k != "computers" {
			if err := json.Unmarshal([]byte(src), &legacy); err != nil {
				return p, nil, err
			}
			return p, legacy, nil
		}
	}
	err = json.Unmarshal([]byte(src), &p)
	return p, nil, err
}

// pricing returns the group's prices per computer (cached briefly: it's read
// on every gateway request).
func (n *Node) pricing() usage.Pricing {
	n.pricingMu.Lock()
	defer n.pricingMu.Unlock()
	if n.pricingCache != nil && time.Since(n.pricingAt) < 10*time.Second {
		return *n.pricingCache
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p := usage.Pricing{}
	rows, err := n.db.QueryContext(ctx, `SELECT key, value FROM settings WHERE key LIKE 'pricing.%'`)
	if err != nil {
		n.Log.Error("reading prices", "err", err)
		return p
	}
	defer rows.Close()
	for rows.Next() {
		var key, src string
		if rows.Scan(&key, &src) != nil {
			continue
		}
		var c usage.ComputerPricing
		if err := json.Unmarshal([]byte(src), &c); err != nil {
			n.Log.Error("a computer's pricing setting is invalid", "key", key, "err", err)
			continue
		}
		if p.Computers == nil {
			p.Computers = map[string]usage.ComputerPricing{}
		}
		p.Computers[strings.TrimPrefix(key, pricingPrefix)] = c
	}
	n.pricingCache, n.pricingAt = &p, time.Now()
	return p
}

func encodePricing(c usage.ComputerPricing) string {
	if c.Hourly == nil && len(c.Models) == 0 {
		return ""
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// writeComputerPricing stores one computer's prices (nothing left = the
// record is removed) and shares them. The caller holds pricingWrite.
func (n *Node) writeComputerPricing(ctx context.Context, computer string, c usage.ComputerPricing) error {
	if computer == "" || len(computer) > 128 {
		return errors.New("which computer?")
	}
	key := pricingPrefix + computer
	if err := n.db.SetSetting(ctx, key, encodePricing(c)); err != nil {
		return err
	}
	n.resetPricingCache()
	// Prices are shared by every computer of the group (DESIGN §15).
	return n.mesh.Records.Capture(ctx, "setting", key)
}

// SetComputerPricing replaces one computer's hourly cost and model prices.
func (n *Node) SetComputerPricing(ctx context.Context, computer string, c usage.ComputerPricing) error {
	n.pricingWrite.Lock()
	defer n.pricingWrite.Unlock()
	return n.writeComputerPricing(ctx, computer, c)
}

// setPricing stores the prices of the computers in p that differ from what is
// stored now; the others are not touched (and so can't be overwritten with
// an older copy). A computer with nothing in it is cleared.
func (n *Node) setPricing(ctx context.Context, p usage.Pricing) error {
	n.pricingWrite.Lock()
	defer n.pricingWrite.Unlock()
	n.resetPricingCache()
	cur := n.pricing()
	for id, c := range p.Computers {
		if encodePricing(c) == encodePricing(cur.Computers[id]) {
			continue
		}
		if err := n.writeComputerPricing(ctx, id, c); err != nil {
			return err
		}
	}
	return nil
}

// migrateSettings tidies settings older versions left behind: the single
// price list becomes one record per computer, and the replicated "features"
// setting that per-account preferences replaced is deleted.
func (n *Node) migrateSettings(ctx context.Context) {
	n.migratePricing(ctx)
	if v, _ := n.db.Setting(ctx, "features"); v != "" {
		n.db.SetSetting(ctx, "features", "")
	}
	if err := n.mesh.Records.Capture(ctx, "setting", "features"); err != nil {
		n.Log.Warn("removing the old features setting", "err", err)
	}
}

// migratePricing splits the older single price list (one setting for every
// computer, or even one list for the whole group) into one record per
// computer and removes it. A computer that already has a record of its own
// keeps it, so a stale copy arriving later can't undo newer prices.
func (n *Node) migratePricing(ctx context.Context) {
	src, err := n.db.Setting(ctx, pricingKey)
	if err != nil || src == "" {
		return
	}
	n.pricingWrite.Lock()
	defer n.pricingWrite.Unlock()
	p, legacy, err := parsePricing(src)
	if err == nil && legacy != nil {
		p = usage.Pricing{Computers: map[string]usage.ComputerPricing{}}
		ids := []string{n.mesh.ID.ID}
		if peers, err := n.mesh.Peers(ctx); err == nil {
			for _, peer := range peers {
				if peer.RevokedAt == nil {
					ids = append(ids, peer.ID)
				}
			}
		}
		for _, id := range ids {
			m := usage.ModelPrices{}
			for pat, u := range legacy {
				m[pat] = u
			}
			p.Computers[id] = usage.ComputerPricing{Models: m}
		}
	}
	for id, c := range p.Computers {
		if have, _ := n.db.Setting(ctx, pricingPrefix+id); have != "" {
			continue
		}
		if err := n.writeComputerPricing(ctx, id, c); err != nil {
			n.Log.Warn("migrating prices to per-computer records", "err", err)
			return
		}
	}
	if err := n.db.SetSetting(ctx, pricingKey, ""); err != nil {
		return
	}
	n.mesh.Records.Capture(ctx, "setting", pricingKey)
	n.resetPricingCache()
}

func (n *Node) resetPricingCache() {
	n.pricingMu.Lock()
	n.pricingCache = nil
	n.pricingMu.Unlock()
	n.resetFacts()
}

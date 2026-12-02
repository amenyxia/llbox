package node

import (
	"context"
	"encoding/json"
	"fmt"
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

// pricingKey is the settings key holding gateway pricing (JSON).
const pricingKey = "gateway.pricing"

// pricing returns the configured per-unit prices (cached briefly: it's read
// on every gateway request).
func (n *Node) pricing() usage.Pricing {
	n.pricingMu.Lock()
	defer n.pricingMu.Unlock()
	if n.pricingCache != nil && time.Since(n.pricingAt) < 10*time.Second {
		return n.pricingCache
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p := usage.Pricing{}
	if src, err := n.db.Setting(ctx, pricingKey); err == nil && src != "" {
		if err := json.Unmarshal([]byte(src), &p); err != nil {
			n.Log.Error("pricing setting is invalid", "err", err)
		}
	}
	n.pricingCache, n.pricingAt = p, time.Now()
	return p
}

// setPricing stores per-unit prices and shares them with the other computers.
func (n *Node) setPricing(ctx context.Context, p usage.Pricing) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(p) == 0 {
		b = nil
	}
	if err := n.db.SetSetting(ctx, pricingKey, string(b)); err != nil {
		return err
	}
	n.resetPricingCache()
	// Prices are shared by every computer of the group (DESIGN §15).
	return n.mesh.Records.Capture(ctx, "setting", pricingKey)
}

func (n *Node) resetPricingCache() {
	n.pricingMu.Lock()
	n.pricingCache = nil
	n.pricingMu.Unlock()
}

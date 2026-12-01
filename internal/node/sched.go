package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/sched"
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
			return n.modelClaims(ctx, x.Model.ID)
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

// modelClaims estimates what a model needs from its files' sizes and
// whether it offloads to the GPU (n-gpu-layers resolved to anything but 0).
// Unknown models or sizes give nil (never evicted for room).
func (n *Node) modelClaims(ctx context.Context, modelID string) sched.Resources {
	m, err := n.models.Get(ctx, modelID)
	if err != nil {
		return nil
	}
	var size int64
	for _, f := range m.Files {
		if f.Role == models.RoleOther {
			continue
		}
		p := f.Path
		if !filepath.IsAbs(p) {
			if p, err = n.files.Abs(p); err != nil {
				continue
			}
		}
		if st, err := os.Stat(p); err == nil {
			size += st.Size()
		}
	}
	offload := true
	if cat, err := n.paramsCatalog(ctx, m.InstallID); err == nil {
		var c models.Canonicalizer
		if cat != nil {
			c = cat
		}
		if eff, err := n.models.Resolve(ctx, m, c, "", nil); err == nil {
			for _, e := range eff {
				if e.Key == "n-gpu-layers" && e.Value == "0" {
					offload = false
				}
			}
		}
	}
	return sched.Estimate(size, n.facts.Get(ctx), offload)
}

package node

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/mesh"
)

// addFakePeer records a peer that was seen just now and advertises d.
func addFakePeer(t *testing.T, n *Node, role, name string, d Descriptor) string {
	t.Helper()
	id := mesh.NewIdentity()
	b, _ := json.Marshal(d)
	_, err := n.db.ExecContext(context.Background(),
		`INSERT INTO mesh_peers (id, name, url, public_key, added_at, last_seen, descriptor, addresses, role)
		 VALUES (?, ?, 'http://127.0.0.1:1', ?, 1, ?, ?, '["http://127.0.0.1:1"]', ?)`,
		id.ID, name, id.PublicKey(), time.Now().UnixMilli(), string(b), role)
	if err != nil {
		t.Fatal(err)
	}
	n.meshRemote.mu.Lock()
	n.meshRemote.at = n.meshRemote.at.AddDate(-1, 0, 0) // drop the cache
	n.meshRemote.mu.Unlock()
	return id.ID
}

func anyone(gateway.Computer) bool { return true }

// A worker only gets traffic for what none of your own computers serve.
func TestWorkersOnlyServeWhatNoMemberDoes(t *testing.T) {
	a := startMeshNode(t, "alpha", "alice")
	ctx := context.Background()
	desc := func(models []string, mounts []string) Descriptor {
		d := Descriptor{Models: []DescribedModel{}, Mounts: []DescribedMount{}}
		for _, m := range models {
			d.Models = append(d.Models, DescribedModel{Model: m, Loaded: true})
		}
		for _, m := range mounts {
			d.Mounts = append(d.Mounts, DescribedMount{Name: m, Running: true, UI: "subdomain"})
		}
		return d
	}
	member := addFakePeer(t, a.n, "member", "beta", desc([]string{"shared"}, []string{"app"}))
	worker := addFakePeer(t, a.n, "worker", "vps", desc([]string{"shared", "only-on-worker"}, []string{"app", "worker-app"}))
	r := a.n.meshRemote

	// A name a member serves goes to the member, even though the worker
	// has it loaded and is idle.
	if got := r.PickModel(ctx, "shared", "openai", false, anyone); got != member {
		t.Fatalf("shared model went to %q, want the member %q", got, member)
	}
	// A name only a worker has goes to it.
	if got := r.PickModel(ctx, "only-on-worker", "openai", false, anyone); got != worker {
		t.Fatalf("worker-only model went to %q, want %q", got, worker)
	}
	// ...unless this very computer has it.
	if got := r.PickModel(ctx, "only-on-worker", "openai", true, anyone); got != "" {
		t.Fatalf("this computer has the model, but it went to %q", got)
	}
	if got := r.PickModel(ctx, "shared", "openai", true, anyone); got != member && got != "" {
		t.Fatalf("shared model with a local route went to %q", got)
	}
	// Mounts are the same.
	if got := r.PickMount(ctx, "app", false, anyone); got != member {
		t.Fatalf("shared mount went to %q, want the member", got)
	}
	if got := r.PickMount(ctx, "worker-app", false, anyone); got != worker {
		t.Fatalf("worker-only mount went to %q", got)
	}
	// The hosts list has every computer's models; the gateway names each once.
	seen := map[string]int{}
	for _, m := range r.Models(ctx) {
		seen[m.Route.Model]++
	}
	if seen["only-on-worker"] != 1 || seen["shared"] != 2 {
		t.Fatalf("listing: %v", seen)
	}

	// With the member offline the worker may serve the shared name.
	a.n.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = 1 WHERE id = ?", member)
	r.mu.Lock()
	r.at = r.at.AddDate(-1, 0, 0)
	r.mu.Unlock()
	if got := r.PickModel(ctx, "shared", "openai", false, anyone); got != worker {
		t.Fatalf("with the member offline the model went to %q, want the worker", got)
	}
}

package node

import (
	"context"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/gateway"
)

// The directory the gateway parses prefixes with, and a pick that only
// ever considers the computers it is allowed.
func TestMeshRemotePrefixesAndAllowedPicks(t *testing.T) {
	a := startMeshNode(t, "alpha", "alice")
	ctx := context.Background()
	d := Descriptor{Models: []DescribedModel{{Model: "shared", Loaded: true}}, Mounts: []DescribedMount{}}
	beta := addFakePeer(t, a.n, "member", "beta", d)
	gamma := addFakePeer(t, a.n, "member", "gamma", d)
	for id, p := range map[string]string{beta: "b", gamma: "g"} {
		if _, err := a.n.db.ExecContext(ctx, "UPDATE mesh_peers SET prefix = ? WHERE id = ?", p, id); err != nil {
			t.Fatal(err)
		}
	}
	// A peer nobody has heard of lately is in the directory but offline.
	a.n.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = 1 WHERE id = ?", gamma)
	r := a.n.meshRemote
	r.mu.Lock()
	r.at = r.at.AddDate(-1, 0, 0)
	r.mu.Unlock()

	dir := r.Directory(ctx)
	if dir.Self.ID != a.n.mesh.ID.ID || !dir.Self.Self {
		t.Fatalf("self: %+v", dir.Self)
	}
	got := map[string]gateway.DirPeer{}
	for _, p := range dir.Peers {
		got[p.Prefix] = p
	}
	if len(got) != 2 || !got["b"].Online || got["g"].Online || got["b"].ID != beta {
		t.Fatalf("directory: %+v", dir.Peers)
	}
	if tg, plain := dir.Parse("g:shared"); tg == nil || tg.ID != gamma || tg.Online || plain != "shared" {
		t.Fatalf("parse: %+v %q", tg, plain)
	}

	// Only allowed computers are candidates.
	onlyGamma := func(c gateway.Computer) bool { return c.ID == gamma }
	if got := r.PickModel(ctx, "shared", "openai", false, onlyGamma); got != "" {
		t.Fatalf("picked %q: gamma is offline and beta isn't allowed", got)
	}
	a.n.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", time.Now().UnixMilli(), gamma)
	r.mu.Lock()
	r.at = r.at.AddDate(-1, 0, 0)
	r.mu.Unlock()
	if got := r.PickModel(ctx, "shared", "openai", false, onlyGamma); got != gamma {
		t.Fatalf("picked %q, want gamma", got)
	}
	none := func(gateway.Computer) bool { return false }
	if got := r.PickModel(ctx, "shared", "openai", false, none); got != "" {
		t.Fatalf("picked %q with nothing allowed", got)
	}
	if got := r.PickMount(ctx, "app", false, none); got != "" {
		t.Fatalf("mount picked %q with nothing allowed", got)
	}
	if !r.HasModel(ctx, beta, "shared", "openai") || r.HasModel(ctx, beta, "other", "openai") || r.HasModel(ctx, "nnope", "shared", "openai") {
		t.Fatal("HasModel")
	}
}

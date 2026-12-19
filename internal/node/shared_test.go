package node

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/protocol"
	"github.com/amenyxia/llbox/internal/usage"
)

// pairNodes links beta to alpha and waits until both know each other.
func pairNodes(t *testing.T) (a, b *meshNode) {
	t.Helper()
	a = startMeshNode(t, "alpha", "alice")
	b = startMeshNode(t, "beta", "bob")
	status, body := a.do(t, "POST", "/api/v2/mesh/invite", "{}")
	if status != 200 {
		t.Fatalf("invite: %d %s", status, body)
	}
	var inv struct{ Code string }
	json.Unmarshal(body, &inv)
	if status, body = b.do(t, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); status != 200 {
		t.Fatalf("join: %d %s", status, body)
	}
	status, hdr, body := httpDo(t, "POST", b.base+"/api/v2/auth/login", nil, `{"username":"alice","password":"correct horse battery"}`)
	if status != 200 {
		t.Fatalf("alice on beta: %d %s", status, body)
	}
	b.setSession(t, hdr, body)
	eventually(t, "both to see each other", func() bool {
		pa, _ := a.n.mesh.Peers(context.Background())
		pb, _ := b.n.mesh.Peers(context.Background())
		return len(pa) == 1 && len(pb) == 1 && pa[0].LastSeen != nil && pb[0].LastSeen != nil
	})
	return a, b
}

func useOn(t *testing.T, n *Node, key string, tokens float64) {
	t.Helper()
	ctx := context.Background()
	adm, err := n.meter.Admit(ctx, key, "m")
	if err != nil {
		t.Fatal(err)
	}
	adm.Done(usage.Units{usage.UnitTokensOut: tokens}, 0)
	if err := n.meter.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}

type usageReply struct {
	Rows []struct {
		KeyID, Target, Unit, Node string
		Amount                    float64
	} `json:"rows"`
	Totals    map[string]map[string]float64 `json:"totals"`
	Computers []struct {
		ID, Name string
		Self     bool
		AsOf     int64 `json:"as_of"`
	} `json:"computers"`
}

// The usage pages show the whole group: totals are the sum over the
// computers, and are the very number limits are enforced on.
func TestUsagePagesAreMeshWideAndMatchEnforcement(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a, b := pairNodes(t)
	status, body := a.do(t, "POST", "/api/v2/keys", `{"name":"k","grants":{"models":["*"]}}`)
	if status != 201 && status != 200 {
		t.Fatalf("create key: %d %s", status, body)
	}
	var kr struct{ Key struct{ ID string } }
	json.Unmarshal(body, &kr)
	key := kr.Key.ID
	eventually(t, "key on beta", func() bool { s, _ := b.do(t, "GET", "/api/v2/keys/"+key+"/limits", ""); return s == 200 })

	useOn(t, a.n, key, 5)
	useOn(t, b.n, key, 10)

	var got usageReply
	eventually(t, "both computers' usage on alpha", func() bool {
		_, body := a.do(t, "GET", "/api/v2/keys/"+key+"/usage", "")
		got = usageReply{}
		json.Unmarshal(body, &got)
		return got.Totals["day"]["tokens_out"] == 15
	})
	perNode := map[string]float64{}
	var sum float64
	for _, r := range got.Rows {
		if r.Unit == "tokens_out" {
			perNode[r.Node] += r.Amount
			sum += r.Amount
		}
	}
	if len(perNode) != 2 || perNode[a.n.mesh.ID.ID] != 5 || perNode[b.n.mesh.ID.ID] != 10 || sum != got.Totals["day"]["tokens_out"] || got.Totals["month"]["tokens_out"] != 15 {
		t.Fatalf("per computer %v, sum %v, totals %v", perNode, sum, got.Totals)
	}
	names := map[string]string{}
	for _, c := range got.Computers {
		names[c.ID] = c.Name
		if c.AsOf == 0 {
			t.Fatalf("no as-of for %s", c.Name)
		}
	}
	if names[a.n.mesh.ID.ID] != "alpha" || names[b.n.mesh.ID.ID] != "beta" {
		t.Fatalf("computers %v", names)
	}
	// All keys, same numbers.
	var all usageReply
	_, body = a.do(t, "GET", "/api/v2/usage", "")
	json.Unmarshal(body, &all)
	var allSum float64
	for _, r := range all.Rows {
		if r.KeyID == key && r.Unit == "tokens_out" {
			allSum += r.Amount
		}
	}
	if allSum != 15 {
		t.Fatalf("usage page total %v", allSum)
	}

	// Enforcement uses that same number: a day quota of 15 is used up, of 16 is not.
	for _, tc := range []struct {
		max  int
		over bool
	}{{15, true}, {16, false}} {
		s, body := a.do(t, "PUT", "/api/v2/keys/"+key+"/limits", fmt.Sprintf(`{"quotas":[{"unit":"tokens_out","period":"day","max":%d}]}`, tc.max))
		if s != 200 {
			t.Fatalf("limits: %d %s", s, body)
		}
		adm, err := a.n.meter.Admit(context.Background(), key, "m")
		if (err != nil) != tc.over {
			t.Fatalf("quota %d with 15 used: err = %v", tc.max, err)
		}
		if adm != nil {
			adm.Done(nil, 0)
		}
	}
}

// Prices are shared; a price set before this started is published once; the
// newest write wins.
func TestPricingIsReplicated(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a := startMeshNode(t, "alpha", "alice")
	// A price from before prices were shared: only in this node's settings.
	aid := a.n.mesh.ID.ID
	pricingKey := pricingPrefix + aid
	if err := a.n.db.SetSetting(ctx, pricingKey, `{"models":{"m":{"tokens_out":2}}}`); err != nil {
		t.Fatal(err)
	}
	if err := a.n.mesh.Records.CaptureAll(ctx); err != nil { // what start-up does
		t.Fatal(err)
	}
	stamp := func(n *Node) string {
		var h string
		n.db.QueryRowContext(ctx, "SELECT hlc FROM mesh_records WHERE kind = 'setting' AND id = ?", pricingKey).Scan(&h)
		return h
	}
	first := stamp(a.n)
	if first == "" {
		t.Fatal("the local price was not published")
	}
	a.n.mesh.Records.CaptureAll(ctx)
	if stamp(a.n) != first {
		t.Fatal("the local price was published twice")
	}

	b := startMeshNode(t, "beta", "bob")
	status, body := a.do(t, "POST", "/api/v2/mesh/invite", "{}")
	if status != 200 {
		t.Fatalf("invite: %d %s", status, body)
	}
	var inv struct{ Code string }
	json.Unmarshal(body, &inv)
	if s, body := b.do(t, "POST", "/api/v2/mesh/join", fmt.Sprintf(`{"code":%q}`, inv.Code)); s != 200 {
		t.Fatalf("join: %d %s", s, body)
	}
	status, hdr, body := httpDo(t, "POST", b.base+"/api/v2/auth/login", nil, `{"username":"alice","password":"correct horse battery"}`)
	if status != 200 {
		t.Fatalf("login: %d %s", status, body)
	}
	b.setSession(t, hdr, body)

	price := func(m *meshNode) float64 {
		_, body := m.do(t, "GET", "/api/v2/gateway/pricing", "")
		var p struct {
			Computers map[string]struct {
				Models map[string]map[string]float64
			}
		}
		json.Unmarshal(body, &p)
		return p.Computers[aid].Models["m"]["tokens_out"]
	}
	eventually(t, "the price on beta", func() bool { return price(b) == 2 })
	// Changing it on beta reaches alpha; the later write wins.
	if s, body := b.do(t, "PUT", "/api/v2/gateway/pricing", `{"computers":{"`+aid+`":{"models":{"m":{"tokens_out":3}}}}}`); s != http.StatusNoContent {
		t.Fatalf("put: %d %s", s, body)
	}
	eventually(t, "the new price on alpha", func() bool { return price(a) == 3 })
	time.Sleep(10 * time.Millisecond)
	if s, body := a.do(t, "PUT", "/api/v2/gateway/pricing", `{"computers":{"`+aid+`":{"models":{"m":{"tokens_out":4}}}}}`); s != http.StatusNoContent {
		t.Fatalf("put: %d %s", s, body)
	}
	eventually(t, "the last write on both", func() bool { return price(a) == 4 && price(b) == 4 })
	if a.n.pricing().Cost(aid, "m", usage.Units{usage.UnitTokensOut: 1}) != 4 {
		t.Fatal("the gateway still prices from the old value")
	}
}

type statsReply struct {
	Hours     int    `json:"hours"`
	Computer  string `json:"computer"`
	Computers []struct{ ID, Name string }
	Targets   []struct {
		Target       string
		Requests     int64
		TokensOut    int64   `json:"tokens_out"`
		GenPerSec    float64 `json:"gen_per_sec"`
		LatencyMS    float64 `json:"latency_ms"`
		Computers    []struct{ Computer, Name string }
		BusySeconds  float64 `json:"busy_seconds"`
		PromptPerSec float64 `json:"prompt_per_sec"`
	}
}

// Closed hours spread to the other computers; the hour in progress is live.
func TestRequestStatsAcrossComputers(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := pairNodes(t)
	st := func(m protocol.Stats) protocol.Stats { return m }
	// Beta served 2 requests earlier today (a closed hour), alpha 1 now.
	past := time.Now().Add(-2 * time.Hour)
	bm := b.n.gw.Metrics()
	bm.SetClock(func() time.Time { return past })
	bm.Record("m", 200, st(protocol.Stats{TokensOut: 10, Duration: 2 * time.Second, TTFT: time.Second, GenPerSec: 30, PromptPerSec: 300}))
	bm.Record("m", 200, st(protocol.Stats{TokensOut: 10, Duration: 4 * time.Second, TTFT: time.Second, GenPerSec: 50, PromptPerSec: 500}))
	bm.SetClock(time.Now)
	b.n.writeRollups(ctx, bm.CloseHours())
	a.n.gw.Metrics().Record("m", 200, st(protocol.Stats{TokensOut: 20, Duration: 3 * time.Second, GenPerSec: 70}))

	var got statsReply
	eventually(t, "beta's hour on alpha", func() bool {
		_, body := a.do(t, "GET", "/api/v2/stats/requests?hours=6&computer=all", "")
		got = statsReply{}
		json.Unmarshal(body, &got)
		return len(got.Targets) == 1 && got.Targets[0].Requests == 3
	})
	tg := got.Targets[0]
	// Token-weighted average: (10*30 + 10*50 + 20*70) / 40 = 55.
	if tg.TokensOut != 40 || len(tg.Computers) != 2 || tg.GenPerSec != 55 || tg.LatencyMS != 3000 || tg.BusySeconds != 9 {
		t.Fatalf("totals %+v", tg)
	}
	// Just one computer.
	_, body := a.do(t, "GET", "/api/v2/stats/requests?hours=6&computer="+b.n.mesh.ID.ID, "")
	got = statsReply{}
	json.Unmarshal(body, &got)
	if len(got.Targets) != 1 || got.Targets[0].Requests != 2 || got.Targets[0].GenPerSec != 40 {
		t.Fatalf("beta only: %+v", got.Targets)
	}
	// The hour in progress is not shared yet, and does not show up on beta.
	_, body = b.do(t, "GET", "/api/v2/stats/requests?hours=6&computer=all", "")
	got = statsReply{}
	json.Unmarshal(body, &got)
	if len(got.Targets) != 1 || got.Targets[0].Requests != 2 {
		t.Fatalf("on beta: %+v", got.Targets)
	}
}

// What a computer last said about itself is shown when it is away, but the
// gateway only routes by what a computer said a moment ago.
func TestStaleDescriptorIsShownNotRouted(t *testing.T) {
	ctx := context.Background()
	n := openOnly(t, "a")
	spy := newPeerSpy(t, func(w http.ResponseWriter) {})
	id := addPeer(t, n, spy.srv.URL)
	desc := `{"id":"x","name":"spy","models":[{"model":"qwen","install":"i","protocols":["openai"],"loaded":true,"busy":0}],"mounts":[],"gpus":[]}`
	set := func(seen time.Time) {
		if _, err := n.db.ExecContext(ctx, "UPDATE mesh_peers SET descriptor = ?, descriptor_at = ?, last_seen = ? WHERE id = ?",
			desc, seen.UnixMilli(), seen.UnixMilli(), id.ID); err != nil {
			t.Fatal(err)
		}
		n.meshRemote.mu.Lock()
		n.meshRemote.at = time.Time{}
		n.meshRemote.mu.Unlock()
	}
	set(time.Now().Add(-3 * time.Hour))
	if live := n.meshRemote.live(ctx); len(live) != 0 {
		t.Fatalf("routing from a descriptor three hours old: %+v", live)
	}
	peers, _ := n.mesh.Peers(ctx)
	if len(peers) != 1 || !strings.Contains(string(peers[0].Descriptor), "qwen") || peers[0].DescriptorAt == nil {
		t.Fatalf("the last-known descriptor isn't shown: %+v", peers)
	}
	set(time.Now())
	if live := n.meshRemote.live(ctx); len(live) != 1 {
		t.Fatalf("a computer seen just now should be routable: %+v", live)
	}
}

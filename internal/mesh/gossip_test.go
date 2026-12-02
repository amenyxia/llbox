package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

func today() int { return dayOf(time.Now()) }

func useRows(n *rnode, rows ...CounterRow) {
	n.m.d.LocalCounters = func(context.Context, int) ([]CounterRow, error) { return rows, nil }
}

func sumFor(t *testing.T, m *Mesh, key string) float64 {
	t.Helper()
	rows, err := m.RemoteUsage(context.Background(), key, 0)
	if err != nil {
		t.Fatal(err)
	}
	var s float64
	for _, r := range rows {
		s += r.Amount
	}
	return s
}

// A - B - C in a row, A and C unable to reach each other: C's counts reach A
// through B, and stay there when C goes away.
func TestCountersSpreadThroughAMember(t *testing.T) {
	ctx := context.Background()
	nodes := chain(t, 3)
	a, b, c := nodes[0], nodes[1], nodes[2]
	if err := canCall(t, a, c); err == nil {
		t.Fatal("A reaches C directly: the test would prove nothing")
	}
	useRows(a, CounterRow{KeyID: "k", Target: "m", Unit: "tokens_out", Day: today(), Amount: 1})
	useRows(b, CounterRow{KeyID: "k", Target: "m", Unit: "tokens_out", Day: today(), Amount: 10})
	useRows(c, CounterRow{KeyID: "k", Target: "m", Unit: "tokens_out", Day: today(), Amount: 100},
		CounterRow{KeyID: "", Target: "m", Unit: "tokens_out", Day: today(), Amount: 7})

	converge(t, "A to hold B's and C's counts", nodes, nil, func() bool { return sumFor(t, a.m, "k") == 110 })
	rows, _ := a.m.RemoteUsageRows(ctx, "*", 0, 99991231)
	byNode := map[string]float64{}
	for _, r := range rows {
		if r.KeyID == "k" {
			byNode[r.Node] += r.Amount
		}
	}
	if byNode[b.id()] != 10 || byNode[c.id()] != 100 || byNode[a.id()] != 0 {
		t.Fatalf("per computer at A: %v", byNode)
	}
	// Accounts' own usage (no key) is shared too, so the usage pages are complete.
	if got := sumFor(t, a.m, ""); got != 7 {
		t.Fatalf("account usage at A = %v", got)
	}
	// B enforces on A and C; nobody counts their own usage as remote.
	if got := sumFor(t, b.m, "k"); got != 101 {
		t.Fatalf("B sees %v", got)
	}
	if got := sumFor(t, c.m, "k"); got != 11 {
		t.Fatalf("C sees %v", got)
	}

	// C goes away. What A knows of it stays, and its "as of" stops moving.
	c.srv.Close()
	b.m.SetPinned(ctx, c.id(), []string{bogus})
	if err := canCall(t, b, c); err == nil {
		t.Fatal("B still reaches C")
	}
	for range 3 { // let what was in flight settle
		a.m.SyncAll(ctx)
		b.m.SyncAll(ctx)
	}
	asOf := a.m.CounterAsOf(ctx)[c.id()]
	if asOf == 0 || asOf > time.Now().UnixMilli() || asOf != b.m.CounterAsOf(ctx)[c.id()] {
		t.Fatalf("as of for C = %d", asOf)
	}
	time.Sleep(30 * time.Millisecond)
	useRows(b, CounterRow{KeyID: "k", Target: "m", Unit: "tokens_out", Day: today(), Amount: 12})
	converge(t, "A to hear B's new count", []*rnode{a, b}, nil, func() bool { return sumFor(t, a.m, "k") == 112 })
	if got := a.m.CounterAsOf(ctx)[c.id()]; got != asOf {
		t.Fatalf("C's as-of moved while it was away: %d -> %d", asOf, got)
	}
	if got := a.m.CounterAsOf(ctx)[b.id()]; got <= asOf {
		t.Fatalf("B's as-of did not move: %d", got)
	}
	if got := a.m.CounterAsOf(ctx)[a.id()]; got < a.m.CounterAsOf(ctx)[b.id()] {
		t.Fatalf("own numbers are always current: %d", got)
	}
}

func dumpCounters(t *testing.T, m *Mesh) []string {
	t.Helper()
	rows, err := m.db.QueryContext(context.Background(), "SELECT node_id, key_id, target, unit, day, amount FROM mesh_counters")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n, k, tg, u string
		var d int
		var a float64
		rows.Scan(&n, &k, &tg, &u, &d, &a)
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%d|%v", n, k, tg, u, d, a))
	}
	sort.Strings(out)
	return out
}

// Merging by max gives the same table in any order, and again and again.
func TestCounterMergeIsIdempotentAndCommutative(t *testing.T) {
	ctx := context.Background()
	var all []CounterRow
	for i := range 40 {
		all = append(all, CounterRow{Node: fmt.Sprintf("n%d", i%3), KeyID: fmt.Sprintf("k%d", i%4), Target: "m", Unit: "requests",
			Day: today() - i%5, Amount: float64(1 + (i*7)%13)})
	}
	apply := func(n *testNode, order []int, times int) {
		for range times {
			for _, i := range order {
				if err := n.m.putCounters(ctx, []CounterRow{all[i]}, nil); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	x, y, z := newTestNode(t, "x"), newTestNode(t, "y"), newTestNode(t, "z")
	fwd := rand.New(rand.NewSource(1)).Perm(len(all))
	rev := rand.New(rand.NewSource(2)).Perm(len(all))
	apply(x, fwd, 1)
	apply(y, rev, 3)
	// z gets the rows in halves with a lower value of everything first.
	low := make([]CounterRow, len(all))
	for i, r := range all {
		r.Amount /= 2
		low[i] = r
	}
	z.m.putCounters(ctx, low, nil)
	apply(z, fwd, 2)
	dx, dy, dz := dumpCounters(t, x.m), dumpCounters(t, y.m), dumpCounters(t, z.m)
	if len(dx) == 0 || !reflect.DeepEqual(dx, dy) || !reflect.DeepEqual(dx, dz) {
		t.Fatalf("the tables differ:\n%v\n%v\n%v", dx, dy, dz)
	}
	// A change that doesn't raise anything is not a change (no new seq).
	before := x.m.maxSeq(ctx, "mesh_counters")
	apply(x, fwd, 1)
	if after := x.m.maxSeq(ctx, "mesh_counters"); after != before {
		t.Fatalf("an unchanged merge moved the cursor: %d -> %d", before, after)
	}
}

// A worker sends no counters or rollups, and what it sends is never taken. A
// member tells a worker none either.
func TestWorkersGetAndGiveNoSharedState(t *testing.T) {
	ctx := context.Background()
	a, w := newTestNode(t, "alpha"), newTestNode(t, "vps")
	a.usage = []CounterRow{{KeyID: "k1", Target: "m", Unit: "requests", Day: today(), Amount: 5}}
	w.usage = []CounterRow{{KeyID: "k1", Target: "m", Unit: "requests", Day: today(), Amount: 99}}
	roll := Rollup{Hour: time.Now().Unix() / 3600, Part: 1, Computer: a.m.ID.ID, Target: "m", Requests: 3}
	if err := a.m.AddRollups(ctx, []Rollup{roll}); err != nil {
		t.Fatal(err)
	}
	roll.Computer = w.m.ID.ID
	if err := w.m.AddRollups(ctx, []Rollup{roll}); err != nil {
		t.Fatal(err)
	}
	pairWorker(t, a, w)
	syncAll(a, w)

	if rows, _ := a.m.RemoteUsageRows(ctx, "*", 0, 99991231); len(rows) != 0 {
		t.Fatalf("the member took a worker's counters: %+v", rows)
	}
	if r, _ := a.m.Rollups(ctx, 0, 1<<40, ""); len(r) != 1 || r[0].Origin != a.m.ID.ID {
		t.Fatalf("the member took a worker's rollups: %+v", r)
	}
	var n int
	w.m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mesh_counters WHERE node_id <> ?", w.m.ID.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("the worker holds %d counters of others", n)
	}
	if r, _ := w.m.Rollups(ctx, 0, 1<<40, ""); len(r) != 1 || r[0].Origin != w.m.ID.ID {
		t.Fatalf("the worker holds rollups of others: %+v", r)
	}
	pa, _ := w.m.Peer(ctx, a.m.ID.ID)
	data, err := w.m.Call(ctx, pa, "GET", "/mesh/sync?since=0&cs=0&rs=0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var resp syncResponse
	json.Unmarshal(data, &resp)
	if len(resp.Counters) != 0 || len(resp.Rollups) != 0 || len(resp.Origins) != 0 {
		t.Fatalf("a member told a worker: %+v", resp)
	}
	// Even a counter claiming to be a worker's, arriving from a member, is dropped.
	m := newTestNode(t, "other")
	pair(t, a, m)
	syncAll(a, m, w)
	rows := []CounterRow{{Node: w.m.ID.ID, KeyID: "k1", Target: "m", Unit: "requests", Day: today(), Amount: 1}}
	pm, _ := a.m.Peer(ctx, m.m.ID.ID)
	resp = syncResponse{Counters: rows}
	var gc gossipCursor
	a.m.takeGossip(ctx, pm, &resp, &gc)
	if r, _ := a.m.RemoteUsageRows(ctx, "*", 0, 99991231); len(r) != 0 {
		t.Fatalf("a worker's counter came in through a member: %+v", r)
	}
}

// Usage the same node sees through RemoteUsage (enforcement) and through the
// per-computer rows (the pages) adds up to the same number.
func TestRemoteUsageAgreesWithRows(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	var rows []CounterRow
	for i, node := range []string{"p", "q", "r"} {
		for d := range 3 {
			rows = append(rows, CounterRow{Node: node, KeyID: "k", Target: fmt.Sprintf("m%d", d), Unit: "tokens_in", Day: today() - d, Amount: float64(i*10 + d + 1)})
		}
	}
	if err := n.m.putCounters(ctx, rows, nil); err != nil {
		t.Fatal(err)
	}
	agg, _ := n.m.RemoteUsage(ctx, "k", 0)
	per, _ := n.m.RemoteUsageRows(ctx, "k", 0, 99991231)
	var a, p float64
	for _, r := range agg {
		a += r.Amount
	}
	for _, r := range per {
		p += r.Amount
	}
	if a != p || a == 0 {
		t.Fatalf("enforcement %v, pages %v", a, p)
	}
}

func rollupAt(origin, computer string, hour int64, part int64, target string, n int64) Rollup {
	return Rollup{Origin: origin, Hour: hour, Part: part, Computer: computer, Target: target, Requests: n,
		LatencyMS: float64(n) * 100, LatencyN: n, TTFTMS: float64(n) * 20, TTFTN: n, PPSum: float64(n) * 500, PPN: n, TGSum: float64(n) * 40, TGN: n,
		TokensOut: n * 10, BusySeconds: float64(n)}
}

// An hour is written once, spreads along the chain, and the numbers add up.
func TestRollupsWriteOnceSpreadAndMerge(t *testing.T) {
	ctx := context.Background()
	nodes := chain(t, 3)
	a, c := nodes[0], nodes[2]
	hour := time.Now().Unix()/3600 - 2
	if err := c.m.AddRollups(ctx, []Rollup{rollupAt("", c.id(), hour, 5, "m", 4)}); err != nil {
		t.Fatal(err)
	}
	// Written once: the same hour again (same part) changes nothing.
	if err := c.m.AddRollups(ctx, []Rollup{rollupAt("", c.id(), hour, 5, "m", 99)}); err != nil {
		t.Fatal(err)
	}
	// A restart inside the hour adds its own piece; the pieces add up.
	if err := c.m.AddRollups(ctx, []Rollup{rollupAt("", c.id(), hour, 6, "m", 6)}); err != nil {
		t.Fatal(err)
	}
	// A is a second computer that served the same model in the same hour.
	if err := a.m.AddRollups(ctx, []Rollup{rollupAt("", a.id(), hour, 1, "m", 10)}); err != nil {
		t.Fatal(err)
	}
	converge(t, "A to hold C's rollups", nodes, nil, func() bool {
		r, _ := a.m.Rollups(ctx, hour, hour, "")
		return len(r) == 3
	})
	rows, _ := a.m.Rollups(ctx, hour, hour, "")
	var total Rollup
	for _, r := range rows {
		total.Add(r)
	}
	if total.Requests != 20 {
		t.Fatalf("requests = %d (the second write of an hour must not count)", total.Requests)
	}
	// Averages come from sums over counts: (4+6+10 requests) -> 100 ms, 500 tok/s, 40 tok/s.
	if got := total.LatencyMS / float64(total.LatencyN); got != 100 {
		t.Fatalf("latency %v", got)
	}
	if got := total.PPSum / float64(total.PPN); got != 500 {
		t.Fatalf("pp %v", got)
	}
	// Per computer.
	if r, _ := a.m.Rollups(ctx, hour, hour, c.id()); len(r) != 2 {
		t.Fatalf("C's rows at A: %d", len(r))
	}
	// Averages across computers are weighted by their counts, not averaged twice.
	slow := rollupAt("", "x", hour, 1, "m", 1)
	slow.LatencyMS = 1000
	fast := rollupAt("", "y", hour, 1, "m", 9)
	fast.LatencyMS = 900
	var mix Rollup
	mix.Add(slow)
	mix.Add(fast)
	if got := mix.LatencyMS / float64(mix.LatencyN); got != 190 {
		t.Fatalf("weighted latency = %v", got)
	}
}

func TestRollupPrunesAfterNinetyDays(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t, "alpha")
	now := time.Now()
	n.m.d.Now = func() time.Time { return now }
	old := now.AddDate(0, 0, -RollupRetentionDays+1).Unix() / 3600
	n.m.AddRollups(ctx, []Rollup{rollupAt("", n.m.ID.ID, old, 1, "m", 1), rollupAt("", n.m.ID.ID, now.Unix()/3600-1, 1, "m", 1)})
	n.m.putCounters(ctx, []CounterRow{{Node: "p", KeyID: "k", Target: "m", Unit: "requests", Day: dayOf(now.AddDate(0, 0, -CounterRetentionDays+1)), Amount: 1}}, nil)
	later := now.AddDate(0, 0, 3)
	n.m.d.Now = func() time.Time { return later }
	if err := n.m.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := n.m.Rollups(ctx, 0, 1<<40, ""); len(r) != 1 {
		t.Fatalf("after pruning %d rollups remain", len(r))
	}
	if rows, _ := n.m.RemoteUsageRows(ctx, "*", 0, 99991231); len(rows) != 0 {
		t.Fatalf("old counters stayed: %+v", rows)
	}
	// Rollups too old to keep are not accepted either.
	n.m.AddRollups(ctx, []Rollup{rollupAt("", n.m.ID.ID, old, 2, "m", 1)})
	if r, _ := n.m.Rollups(ctx, 0, 1<<40, ""); len(r) != 1 {
		t.Fatalf("an expired rollup was stored: %d", len(r))
	}
}

// What a peer last said about itself is kept while it is offline, and an
// answer that carries no description doesn't wipe it.
func TestLastKnownDescriptorKept(t *testing.T) {
	ctx := context.Background()
	a, b := newTestNode(t, "alpha"), newTestNode(t, "beta")
	pair(t, a, b)
	syncAll(a, b)
	syncAll(a, b)
	p, _ := a.m.Peer(ctx, b.m.ID.ID)
	if p.DescriptorAt == nil || p.LastSeen == nil || string(p.Descriptor) == "" {
		t.Fatalf("no descriptor kept: %+v", p)
	}
	at, last := *p.DescriptorAt, string(p.Descriptor)
	b.srv.Close() // beta goes away
	time.Sleep(5 * time.Millisecond)
	a.m.SyncAll(ctx)
	p, _ = a.m.Peer(ctx, b.m.ID.ID)
	if string(p.Descriptor) != last || p.DescriptorAt == nil || *p.DescriptorAt != at {
		t.Fatalf("the last-known descriptor changed while the peer was away: %s %v", p.Descriptor, p.DescriptorAt)
	}
	a.m.setPeerStatus(ctx, b.m.ID.ID, nil, "")
	p, _ = a.m.Peer(ctx, b.m.ID.ID)
	if string(p.Descriptor) != last || *p.DescriptorAt != at {
		t.Fatalf("an empty answer wiped the descriptor: %s", p.Descriptor)
	}
	// It survives a restart (it is in the database).
	again := New(a.m.d)
	p, _ = again.Peer(ctx, b.m.ID.ID)
	if string(p.Descriptor) != last {
		t.Fatalf("not persisted: %s", p.Descriptor)
	}
}

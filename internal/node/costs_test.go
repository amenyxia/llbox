package node

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/usage"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func putHourly(t *testing.T, m *meshNode, computer, body string) {
	t.Helper()
	if s, b := m.do(t, "PUT", "/api/v2/costs/computers/"+computer+"/hourly", body); s != http.StatusNoContent {
		t.Fatalf("hourly: %d %s", s, b)
	}
}

func estimates(t *testing.T, m *meshNode, q string) []costs.ModelEstimate {
	t.Helper()
	s, body := m.do(t, "GET", "/api/v2/costs/estimates"+q, "")
	if s != 200 {
		t.Fatalf("estimates: %d %s", s, body)
	}
	var r costs.Report
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	return r.Estimates
}

// rollup adds a closed-hour record as if computer had served model.
func addRollup(t *testing.T, n *Node, computer, model string, hourOffset int64, requests int64, pp, tg, busy float64) {
	t.Helper()
	r := mesh.Rollup{Hour: time.Now().Unix()/3600 - hourOffset, Part: 1 + hourOffset, Computer: computer, Target: model,
		Requests: requests, PPSum: pp * float64(requests), PPN: requests, TGSum: tg * float64(requests), TGN: requests, BusySeconds: busy}
	if err := n.mesh.AddRollups(context.Background(), []mesh.Rollup{r}); err != nil {
		t.Fatal(err)
	}
}

// The same model has its own speed and its own hourly cost on each
// computer, and each computer's estimate uses its own.
func TestEstimatesUseTheRightComputer(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a, b := pairNodes(t)
	aid, bid := a.n.mesh.ID.ID, b.n.mesh.ID.ID
	putHourly(t, a, aid, `{"kind":"rent","per_hour":3.6}`)
	putHourly(t, a, bid, `{"kind":"own","watts_busy":400,"kwh_price":0.25}`) // 0.10 an hour
	eventually(t, "hourly costs on beta", func() bool {
		var p struct {
			Computers map[string]usage.ComputerPricing
		}
		_, body := b.do(t, "GET", "/api/v2/gateway/pricing", "")
		json.Unmarshal(body, &p)
		return p.Computers[aid].Hourly != nil && p.Computers[bid].Hourly != nil
	})
	addRollup(t, a.n, aid, "m", 1, 10, 1000, 100, 60)
	addRollup(t, a.n, bid, "m", 1, 10, 500, 50, 30)

	got := map[string]costs.ModelEstimate{}
	for _, e := range estimates(t, a, "?model=m") {
		got[e.Computer] = e
	}
	ea, eb := got[aid], got[bid]
	if ea.Out == nil || eb.Out == nil || ea.In == nil || eb.In == nil {
		t.Fatalf("missing estimates: %+v %+v", ea, eb)
	}
	// 3.6/h at 100 tok/s = 10 per million out, 1 per million in.
	if !near(*ea.Out, 10) || !near(*ea.In, 1) || !near(*ea.Cached, 0.01) {
		t.Fatalf("alpha: in %v out %v cached %v", *ea.In, *ea.Out, *ea.Cached)
	}
	// 0.10/h at 50 tok/s = 0.5555 per million out.
	if !near(*eb.Out, 0.1/(50*3600)*1e6) || !near(*eb.In, 0.1/(500*3600)*1e6) {
		t.Fatalf("beta: in %v out %v", *eb.In, *eb.Out)
	}
	if ea.TGSource != costs.SourceMeasured || ea.TGRequests != 10 || ea.ComputerName != "alpha" || eb.ComputerName != "beta" {
		t.Fatalf("source or name: %+v %+v", ea, eb)
	}
	// One computer only.
	if one := estimates(t, a, "?model=m&computer="+bid); len(one) != 1 || one[0].Computer != bid {
		t.Fatalf("one computer: %+v", one)
	}
	// Without a model, every model with a known speed.
	if all := estimates(t, a, ""); len(all) != 2 {
		t.Fatalf("all: %+v", all)
	}
	// A model nobody runs gives nothing; asked about one computer it says why.
	if none := estimates(t, a, "?model=ghost"); len(none) != 0 {
		t.Fatalf("ghost: %+v", none)
	}
	if one := estimates(t, a, "?model=ghost&computer="+aid); len(one) != 1 || one[0].Out != nil || one[0].Reason == "" {
		t.Fatalf("ghost on alpha: %+v", one)
	}
}

// Measured averages (enough real requests) win over a benchmark; with too few
// requests the benchmark is used; benchmarks are shared with the group.
func TestEstimateSourceMeasuredOrBenchmark(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := pairNodes(t)
	aid := a.n.mesh.ID.ID
	putHourly(t, a, aid, `{"kind":"rent","per_hour":3.6}`)
	if err := a.n.SaveBenchmark(ctx, "m", costs.Benchmark{PP: 400, TG: 40, At: 1700000000000}); err != nil {
		t.Fatal(err)
	}
	if err := a.n.SaveBenchmark(ctx, "m", costs.Benchmark{}); err != nil { // an empty run changes nothing
		t.Fatal(err)
	}
	first := estimates(t, a, "?model=m&computer="+aid)[0]
	if first.TGSource != costs.SourceBenchmark || first.TG != 40 || first.BenchmarkAt != 1700000000000 || first.Out == nil || !near(*first.Out, 3.6/(40*3600)*1e6) {
		t.Fatalf("benchmark only: %+v", first)
	}
	// Few measured requests: still the benchmark.
	addRollup(t, a.n, aid, "m", 2, costs.MinRequests-1, 900, 90, 10)
	if e := estimates(t, a, "?model=m&computer="+aid)[0]; e.TGSource != costs.SourceBenchmark {
		t.Fatalf("too few requests: %+v", e)
	}
	// The benchmark reaches the other computer.
	eventually(t, "the benchmark on beta", func() bool {
		es := estimates(t, b, "?model=m&computer="+aid)
		return len(es) == 1 && es[0].TGSource == costs.SourceBenchmark && es[0].TG == 40
	})
	// Enough requests: measured wins.
	addRollup(t, a.n, aid, "m", 3, costs.MinRequests, 900, 90, 10)
	e := estimates(t, a, "?model=m&computer="+aid)[0]
	if e.TGSource != costs.SourceMeasured || e.PPSource != costs.SourceMeasured || !near(e.TG, 90) || !near(e.PP, 900) {
		t.Fatalf("measured: %+v", e)
	}
	// Rollups older than a week don't count.
	addRollup(t, a.n, aid, "old", 24*8, 50, 1, 1, 1)
	for _, e := range estimates(t, a, "") {
		if e.Model == "old" {
			t.Fatalf("a week-old rollup was used: %+v", e)
		}
	}
}

// Estimated cost is the busy time times the hourly cost; running cost is the
// hours of the period at the hourly cost of a rented computer.
func TestCostSummaryMatchesRollups(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	a := startMeshNode(t, "alpha", "alice")
	aid := a.n.mesh.ID.ID
	putHourly(t, a, aid, `{"kind":"rent","per_hour":3.6}`)
	addRollup(t, a.n, aid, "m", 0, 4, 100, 10, 1800)
	addRollup(t, a.n, aid, "m2", 0, 1, 100, 10, 1800)
	today := time.Now().UTC().Format("2006-01-02")
	s, body := a.do(t, "GET", "/api/v2/costs/summary?from="+today+"&to="+today, "")
	if s != 200 {
		t.Fatalf("summary: %d %s", s, body)
	}
	var sum costs.Summary
	json.Unmarshal(body, &sum)
	if len(sum.Computers) != 1 {
		t.Fatalf("computers: %+v", sum)
	}
	c := sum.Computers[0]
	if !near(c.BusySeconds, 3600) || !near(c.Estimated, 3.6) {
		t.Fatalf("estimated: %+v", c)
	}
	if !near(c.Running, sum.Hours*3.6) || sum.Hours <= 0 || sum.Hours > 24 {
		t.Fatalf("running %v over %v hours", c.Running, sum.Hours)
	}
	if !near(sum.Estimated, 3.6) || !near(sum.Running, c.Running) {
		t.Fatalf("totals: %+v", sum)
	}
	// Your own hardware: only idle electricity is a running cost.
	putHourly(t, a, aid, `{"kind":"own","watts_busy":500,"watts_idle":50,"kwh_price":0.2}`)
	_, body = a.do(t, "GET", "/api/v2/costs/summary?from="+today+"&to="+today, "")
	json.Unmarshal(body, &sum)
	c = sum.Computers[0]
	if !near(c.Estimated, 0.1) || !near(c.Running, (sum.Hours-1)*0.01) {
		t.Fatalf("own hardware: %+v (hours %v)", c, sum.Hours)
	}
	// Clearing it.
	putHourly(t, a, aid, `{}`)
	_, body = a.do(t, "GET", "/api/v2/costs/summary?from="+today+"&to="+today, "")
	sum = costs.Summary{}
	json.Unmarshal(body, &sum)
	if sum.Computers[0].Hourly != nil || sum.Estimated != 0 || sum.Running != 0 {
		t.Fatalf("cleared: %+v", sum)
	}
	if s, _ := a.do(t, "PUT", "/api/v2/costs/computers/"+aid+"/hourly", `{"kind":"rent","per_hour":-1}`); s != 400 {
		t.Fatalf("negative: %d", s)
	}
	if s, _ := a.do(t, "GET", "/api/v2/costs/summary?from=nope", ""); s != 400 {
		t.Fatalf("bad date: %d", s)
	}
}

// The single price list of the first versions becomes every current
// computer's own model prices, once.
func TestPricingMigrationHappensOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	ctx := context.Background()
	a, b := pairNodes(t)
	aid, bid := a.n.mesh.ID.ID, b.n.mesh.ID.ID
	if err := a.n.db.SetSetting(ctx, pricingKey, `{"m":{"tokens_out":2},"qwen*":{"tokens_in":1}}`); err != nil {
		t.Fatal(err)
	}
	a.n.resetPricingCache()
	a.n.migratePricing(ctx)
	p := a.n.pricing()
	for _, id := range []string{aid, bid} {
		if p.Cost(id, "m", usage.Units{usage.UnitTokensOut: 1}) != 2 || p.Cost(id, "qwen3", usage.Units{usage.UnitTokensIn: 1}) != 1 {
			t.Fatalf("computer %s didn't get the old prices: %+v", id, p)
		}
	}
	src, _ := a.n.db.Setting(ctx, pricingKey)
	// Prices change afterwards; a second start must not bring the old ones back.
	if s, body := a.do(t, "PUT", "/api/v2/gateway/pricing", fmt.Sprintf(`{"computers":{%q:{"models":{"m":{"tokens_out":5}}}}}`, aid)); s != http.StatusNoContent {
		t.Fatalf("put: %d %s", s, body)
	}
	a.n.migratePricing(ctx)
	if got := a.n.pricing(); got.Cost(aid, "m", usage.Units{usage.UnitTokensOut: 1}) != 5 || got.Cost(bid, "m", usage.Units{usage.UnitTokensOut: 1}) != 0 {
		t.Fatalf("migrated twice: %+v", got)
	}
	if now, _ := a.n.db.Setting(ctx, pricingKey); now == src {
		t.Fatal("the new prices were not stored")
	}
	// The migrated prices reached the other computer (and are the new shape).
	eventually(t, "the new prices on beta", func() bool {
		return b.n.pricing().Cost(aid, "m", usage.Units{usage.UnitTokensOut: 1}) == 5
	})
}

// The same model is priced differently on two computers.
func TestSameModelPricedPerComputer(t *testing.T) {
	if testing.Short() {
		t.Skip("starts two nodes")
	}
	a, b := pairNodes(t)
	aid, bid := a.n.mesh.ID.ID, b.n.mesh.ID.ID
	body := fmt.Sprintf(`{"computers":{%q:{"models":{"m":{"tokens_out":1}}},%q:{"models":{"m":{"tokens_out":7}}}}}`, aid, bid)
	if s, out := a.do(t, "PUT", "/api/v2/gateway/pricing", body); s != http.StatusNoContent {
		t.Fatalf("put: %d %s", s, out)
	}
	eventually(t, "prices on beta", func() bool {
		p := b.n.pricing()
		return p.Cost(bid, "m", usage.Units{usage.UnitTokensOut: 1}) == 7
	})
	p := b.n.pricing()
	if p.Cost(aid, "m", usage.Units{usage.UnitTokensOut: 10}) != 10 || p.Cost(bid, "m", usage.Units{usage.UnitTokensOut: 10}) != 70 {
		t.Fatalf("%+v", p)
	}
	if s, _ := a.do(t, "PUT", "/api/v2/gateway/pricing", `{"computers":{"x":{"hourly":{"kind":"own","watts_busy":-3}}}}`); s != 400 {
		t.Fatalf("a bad hourly cost: %d", s)
	}
}

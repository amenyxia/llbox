package node

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/usage"
)

// Cost estimates (DESIGN §8). Each computer's hourly cost lives in the
// pricing setting beside its model prices; benchmarks are one replicated
// setting per computer (only that computer writes its own).

const (
	currencyKey = "costs.currency"
	benchPrefix = "costs.bench."
)

// Currency is the money symbol or code shown with prices (net-wide).
func (n *Node) Currency(ctx context.Context) string {
	if v, _ := n.db.Setting(ctx, currencyKey); v != "" {
		return v
	}
	return "$"
}

// SetCurrency changes it.
func (n *Node) SetCurrency(ctx context.Context, c string) error {
	c = strings.TrimSpace(c)
	if utf8.RuneCountInString(c) > 8 {
		return errors.New("the currency is a symbol or short code, like $ or EUR")
	}
	if c == "$" {
		c = ""
	}
	if err := n.db.SetSetting(ctx, currencyKey, c); err != nil {
		return err
	}
	return n.mesh.Records.Capture(ctx, "setting", currencyKey)
}

// SetHourly sets (nil clears) one computer's hourly cost, leaving its model
// prices alone.
func (n *Node) SetHourly(ctx context.Context, computer string, h *costs.Hourly) error {
	if computer == "" || len(computer) > 128 {
		return errors.New("which computer?")
	}
	if h != nil {
		if err := h.Validate(); err != nil {
			return err
		}
	}
	n.pricingWrite.Lock()
	defer n.pricingWrite.Unlock()
	n.resetPricingCache()
	c := n.pricing().Computers[computer]
	c.Hourly = h
	return n.writeComputerPricing(ctx, computer, c)
}

// ---- benchmarks ---------------------------------------------------------------

type benchSet map[string]costs.Benchmark // model -> latest run

func (n *Node) benchmarks(ctx context.Context, computer string) benchSet {
	out := benchSet{}
	if src, _ := n.db.Setting(ctx, benchPrefix+computer); src != "" {
		_ = json.Unmarshal([]byte(src), &out)
	}
	return out
}

// SaveBenchmark remembers a prompt-tester run of model on this computer, and
// shares it with the group.
func (n *Node) SaveBenchmark(ctx context.Context, model string, b costs.Benchmark) error {
	if b.PP <= 0 && b.TG <= 0 {
		return nil
	}
	n.pricingWrite.Lock()
	defer n.pricingWrite.Unlock()
	key := benchPrefix + n.mesh.ID.ID
	set := n.benchmarks(ctx, n.mesh.ID.ID)
	if b.At == 0 {
		b.At = time.Now().UnixMilli()
	}
	set[model] = b
	raw, err := json.Marshal(set)
	if err != nil {
		return err
	}
	if err := n.db.SetSetting(ctx, key, string(raw)); err != nil {
		return err
	}
	return n.mesh.Records.Capture(ctx, "setting", key)
}

// ---- measured speed -------------------------------------------------------------

// rollupsBetween returns the shared rollups of hours [from, cur] plus this
// computer's hour in progress.
func (n *Node) rollupsBetween(ctx context.Context, from, cur int64) ([]mesh.Rollup, error) {
	rolls, err := n.mesh.Rollups(ctx, from, cur, "")
	if err != nil {
		return nil, err
	}
	for _, b := range n.gw.Metrics().Live() {
		if r := n.rollupOf(b); r.Hour >= from && r.Hour <= cur {
			r.Origin = n.mesh.ID.ID
			rolls = append(rolls, r)
		}
	}
	return rolls, nil
}

type pair struct{ computer, model string }

func (n *Node) measuredSpeeds(ctx context.Context) (map[pair]*costs.Measured, error) {
	cur := time.Now().Unix() / 3600
	rolls, err := n.rollupsBetween(ctx, cur-costs.MeasureDays*24+1, cur)
	if err != nil {
		return nil, err
	}
	sums := map[pair]*mesh.Rollup{}
	for _, r := range rolls {
		if strings.HasPrefix(r.Target, "mount:") {
			continue
		}
		k := pair{r.Computer, r.Target}
		if sums[k] == nil {
			sums[k] = &mesh.Rollup{}
		}
		sums[k].Add(r)
	}
	out := map[pair]*costs.Measured{}
	for k, s := range sums {
		m := &costs.Measured{PPN: s.PPN, TGN: s.TGN, Requests: s.Requests, SinceHours: costs.MeasureDays * 24}
		if s.PPN > 0 {
			m.PP = s.PPSum / float64(s.PPN)
		}
		if s.TGN > 0 {
			m.TG = s.TGSum / float64(s.TGN)
		}
		out[k] = m
	}
	return out, nil
}

// liveComputers are the computers that can still be priced.
func (n *Node) liveComputers(ctx context.Context) []api.Computer {
	var out []api.Computer
	for _, c := range n.computers(ctx) {
		if !c.Removed {
			out = append(out, c)
		}
	}
	return out
}

// Estimates works out the cost per million tokens of model (or every model
// with a known speed, when empty) on computer (or every computer, when empty).
func (n *Node) Estimates(ctx context.Context, model, computer string) (*costs.Report, error) {
	measured, err := n.measuredSpeeds(ctx)
	if err != nil {
		return nil, err
	}
	pricing := n.pricing()
	rep := &costs.Report{Currency: n.Currency(ctx), Estimates: []costs.ModelEstimate{}, CachedFraction: costs.CachedFraction,
		MeasureDays: costs.MeasureDays, MinRequests: costs.MinRequests, Note: costs.ReportNote}
	for _, c := range n.liveComputers(ctx) {
		if computer != "" && c.ID != computer {
			continue
		}
		bench := n.benchmarks(ctx, c.ID)
		models := map[string]bool{}
		if model != "" {
			models[model] = true
		}
		if model == "" {
			for k := range measured {
				if k.computer == c.ID {
					models[k.model] = true
				}
			}
			for m := range bench {
				models[m] = true
			}
		}
		names := make([]string, 0, len(models))
		for m := range models {
			names = append(names, m)
		}
		sort.Strings(names)
		for _, m := range names {
			var meas *costs.Measured
			meas = measured[pair{c.ID, m}]
			var bm *costs.Benchmark
			if b, ok := bench[m]; ok {
				bm = &b
			}
			if model != "" && computer == "" && meas == nil && bm == nil {
				continue // this computer doesn't run it
			}
			var h costs.Hourly
			if hp := pricing.Computers[c.ID].Hourly; hp != nil {
				h = *hp
			}
			rep.Estimates = append(rep.Estimates, estimateFor(c, m, h, costs.Choose(meas, bm)))
		}
	}
	return rep, nil
}

func estimateFor(c api.Computer, model string, h costs.Hourly, s costs.Speed) costs.ModelEstimate {
	e := costs.ModelEstimate{
		Model: model, Computer: c.ID, ComputerName: c.Name,
		PP: s.PP, TG: s.TG, PPSource: s.PPSource, TGSource: s.TGSource,
		PPRequests: s.PPRequests, TGRequests: s.TGRequests, BenchmarkAt: s.BenchmarkAt,
		PerHour:  h.Busy(),
		Estimate: costs.Compute(h, s),
	}
	switch {
	case s.PP == 0 && s.TG == 0:
		e.Reason = "No speed yet: run the benchmark in the prompt tester, or use the model for a while."
	case !h.Set():
		e.Reason = "Set what " + c.Name + " costs per hour to get an estimate."
	}
	return e
}

// CostSummary adds up what each computer cost between two days (UTC).
func (n *Node) CostSummary(ctx context.Context, from, to time.Time) (*costs.Summary, error) {
	now := time.Now().UTC()
	oldest := now.AddDate(0, 0, -mesh.RollupRetentionDays)
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	if start.Before(oldest) {
		start = oldest.Truncate(time.Hour)
	}
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	if end.After(now) {
		end = now
	}
	hours := end.Sub(start).Hours()
	if hours < 0 {
		hours = 0
	}
	rolls, err := n.rollupsBetween(ctx, start.Unix()/3600, (end.Unix()-1)/3600)
	if err != nil {
		return nil, err
	}
	busy := map[string]float64{}
	for _, r := range rolls {
		busy[r.Computer] += r.BusySeconds
	}
	pricing := n.pricing()
	sum := &costs.Summary{Currency: n.Currency(ctx), From: start.Format("2006-01-02"), To: to.Format("2006-01-02"), Hours: hours,
		Computers: []costs.ComputerCost{}}
	for _, c := range n.liveComputers(ctx) {
		cc := costs.ComputerCost{Computer: c.ID, Name: c.Name, Hourly: pricing.Computers[c.ID].Hourly, BusySeconds: busy[c.ID]}
		if cc.Hourly != nil {
			cc.PerHour = cc.Hourly.Busy()
			cc.Estimated, cc.Running = costs.Period(*cc.Hourly, hours, cc.BusySeconds)
		}
		sum.Estimated += cc.Estimated
		sum.Running += cc.Running
		sum.Computers = append(sum.Computers, cc)
	}
	return sum, nil
}

// costsAPI adapts the node to the API.
type costsAPI struct{ n *Node }

func (c costsAPI) Currency(ctx context.Context) string             { return c.n.Currency(ctx) }
func (c costsAPI) SetCurrency(ctx context.Context, s string) error { return c.n.SetCurrency(ctx, s) }
func (c costsAPI) SetHourly(ctx context.Context, computer string, h *costs.Hourly) error {
	return c.n.SetHourly(ctx, computer, h)
}
func (c costsAPI) SaveBenchmark(ctx context.Context, model string, b costs.Benchmark) error {
	return c.n.SaveBenchmark(ctx, model, b)
}
func (c costsAPI) Estimates(ctx context.Context, model, computer string) (*costs.Report, error) {
	return c.n.Estimates(ctx, model, computer)
}
func (c costsAPI) Summary(ctx context.Context, from, to time.Time) (*costs.Summary, error) {
	return c.n.CostSummary(ctx, from, to)
}

var _ api.Costs = costsAPI{}

// ---- what ":cheap" and ":fast" know ----------------------------------------------

type factsEntry struct {
	at    time.Time
	facts map[string]gateway.ModelFacts
}

// factsTTL is how long a model's prices and speeds are reused: they are read on
// every request that asks for the cheapest or fastest computer.
const factsTTL = 15 * time.Second

// modelFacts says, per computer (node id), what model costs per million
// tokens (the computer's own price for it, else the cost estimate) and how
// fast it generates (measured, else benchmarked).
func (n *Node) modelFacts(ctx context.Context, model string) map[string]gateway.ModelFacts {
	n.factsMu.Lock()
	if e, ok := n.factsCache[model]; ok && time.Since(e.at) < factsTTL {
		n.factsMu.Unlock()
		return e.facts
	}
	n.factsMu.Unlock()
	out := map[string]gateway.ModelFacts{}
	if rep, err := n.Estimates(ctx, model, ""); err == nil {
		for _, e := range rep.Estimates {
			out[e.Computer] = gateway.ModelFacts{OutPerMillion: e.Out, InPerMillion: e.In, TG: e.TG}
		}
	}
	for id, c := range n.pricing().Computers {
		u, ok := c.Models.Lookup(model)
		if !ok {
			continue
		}
		f := out[id]
		if v, ok := u[usage.UnitTokensOut]; ok {
			v *= 1e6
			f.OutPerMillion = &v
		}
		if v, ok := u[usage.UnitTokensIn]; ok {
			v *= 1e6
			f.InPerMillion = &v
		}
		out[id] = f
	}
	n.factsMu.Lock()
	if n.factsCache == nil || len(n.factsCache) > 256 {
		n.factsCache = map[string]factsEntry{}
	}
	n.factsCache[model] = factsEntry{time.Now(), out}
	n.factsMu.Unlock()
	return out
}

// resetFacts forgets the reused prices (they changed).
func (n *Node) resetFacts() {
	n.factsMu.Lock()
	n.factsCache = nil
	n.factsMu.Unlock()
}

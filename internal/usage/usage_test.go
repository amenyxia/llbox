package usage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

func newDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func setup(t *testing.T) (*Meter, *clock, *store.DB) {
	db := newDB(t)
	c := &clock{t: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)}
	return NewMeter(db, c.now), c, db
}

func limitErr(t *testing.T, err error) *LimitError {
	t.Helper()
	var le *LimitError
	if !errors.As(err, &le) {
		t.Fatalf("want *LimitError, got %v", err)
	}
	return le
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		l    Limits
		ok   bool
	}{
		{"zero", Limits{}, true},
		{"full", Limits{RPM: 5, Concurrent: 2, WarnAt: 0.8, Quotas: []Quota{{Unit: "cost", Period: "month", Max: 5, Target: "Qwen-*"}}}, true},
		{"neg rpm", Limits{RPM: -1}, false},
		{"neg conc", Limits{Concurrent: -1}, false},
		{"warn high", Limits{WarnAt: 1.5}, false},
		{"bad unit", Limits{Quotas: []Quota{{Unit: "bananas", Period: "day", Max: 1}}}, false},
		{"bad period", Limits{Quotas: []Quota{{Unit: "images", Period: "week", Max: 1}}}, false},
		{"zero max", Limits{Quotas: []Quota{{Unit: "images", Period: "day", Max: 0}}}, false},
		{"bad glob", Limits{Quotas: []Quota{{Unit: "images", Period: "day", Max: 1, Target: "[a"}}}, false},
	}
	for _, c := range cases {
		if err := c.l.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: err=%v", c.name, err)
		}
	}
}

func TestPricingSpecificity(t *testing.T) {
	p := ModelPrices{
		"*":             {"tokens_out": 1},
		"Qwen-*":        {"tokens_out": 2},
		"Qwen-27B":      {"tokens_out": 3, "tokens_in": 1},
		"mount:comfyui": {"images": 0.5, "cost": 99},
		"Q*":            {"tokens_out": 7},
		"Qw*":           {"tokens_out": 9},
	}
	u := Units{"tokens_out": 10, "tokens_in": 100, "images": 2}
	cases := []struct {
		target string
		want   float64
	}{
		{"Qwen-27B", 130},
		{"Qwen-7B", 20},
		{"Other", 10},
		{"mount:comfyui", 1},
		{"org/Other", 10},
	}
	for _, c := range cases {
		if got := p.Cost(c.target, u); got != c.want {
			t.Errorf("%s: %v want %v", c.target, got, c.want)
		}
	}
	if (ModelPrices{"a": {"images": 1}}).Cost("b", u) != 0 {
		t.Error("no match should be free")
	}
	// tie on specificity: lexical first
	tie := ModelPrices{"a?c": {"images": 1}, "ab?": {"images": 2}}
	if got := tie.Cost("abc", Units{"images": 1}); got != 1 {
		t.Errorf("tie: %v", got)
	}
}

func TestLimitsRoundTrip(t *testing.T) {
	m, _, db := setup(t)
	ctx := context.Background()
	l := Limits{RPM: 3, Quotas: []Quota{{Unit: "requests", Period: "day", Max: 10}}}
	if err := m.SetLimits(ctx, "k1", l); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Limits(ctx, "k1")
	if got.RPM != 3 || len(got.Quotas) != 1 {
		t.Fatalf("%+v", got)
	}
	m2 := NewMeter(db, nil)
	got, err := m2.Limits(ctx, "k1")
	if err != nil || got.RPM != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if err := m.SetLimits(ctx, "k1", Limits{RPM: -2}); err == nil {
		t.Fatal("invalid accepted")
	}
	if err := m.DeleteKey(ctx, "k1"); err != nil {
		t.Fatal(err)
	}
	got, _ = NewMeter(db, nil).Limits(ctx, "k1")
	if !got.isZero() {
		t.Fatalf("not deleted: %+v", got)
	}
}

func TestRPMWindow(t *testing.T) {
	m, c, _ := setup(t)
	ctx := context.Background()
	m.SetLimits(ctx, "k", Limits{RPM: 3})
	for i := 0; i < 3; i++ {
		a, err := m.Admit(ctx, "k", "m")
		if err != nil {
			t.Fatal(err)
		}
		a.Done(nil, 0)
		c.add(10 * time.Second)
	}
	// t=30s: stamps at 0,10,20
	_, err := m.Admit(ctx, "k", "m")
	le := limitErr(t, err)
	if le.Limit != "rpm" || !le.Reset.Equal(time.Date(2026, 3, 10, 12, 1, 0, 0, time.UTC)) {
		t.Fatalf("%+v", le)
	}
	if !strings.Contains(le.Message, "per minute") {
		t.Fatal(le.Message)
	}
	c.add(30 * time.Second) // t=60s: first stamp expires
	a, err := m.Admit(ctx, "k", "m")
	if err != nil {
		t.Fatal(err)
	}
	a.Done(nil, 0)
	if _, err := m.Admit(ctx, "k", "m"); err == nil {
		t.Fatal("should be limited again")
	}
}

func TestConcurrentSlots(t *testing.T) {
	m, _, _ := setup(t)
	ctx := context.Background()
	m.SetLimits(ctx, "k", Limits{Concurrent: 2})
	a1, _ := m.Admit(ctx, "k", "m")
	a2, _ := m.Admit(ctx, "k", "m")
	_, err := m.Admit(ctx, "k", "m")
	if le := limitErr(t, err); le.Limit != "concurrent" {
		t.Fatal(le)
	}
	a1.Done(nil, 0)
	a1.Done(nil, 0) // double Done must not free a second slot
	a3, err := m.Admit(ctx, "k", "m")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Admit(ctx, "k", "m"); err == nil {
		t.Fatal("double Done leaked a slot")
	}
	a2.Done(nil, 0)
	a3.Done(nil, 0)
	tot, _ := m.Totals(ctx, "k")
	if tot["day"]["requests"] != 3 {
		t.Fatalf("%v", tot)
	}
}

func TestQuotas(t *testing.T) {
	m, c, _ := setup(t)
	ctx := context.Background()
	m.SetLimits(ctx, "k", Limits{WarnAt: 0.5, Quotas: []Quota{
		{Unit: "tokens_out", Period: "day", Max: 1000000},
		{Unit: "images", Period: "month", Max: 4, Target: "mount:*"},
		{Unit: "cost", Period: "day", Max: 1.5, Target: "Qwen-27B"},
	}})
	do := func(target string, u Units, cost float64) error {
		a, err := m.Admit(ctx, "k", target)
		if err != nil {
			return err
		}
		a.Done(u, cost)
		return nil
	}
	if err := do("Qwen-27B", Units{"tokens_out": 600000}, 1.0); err != nil {
		t.Fatal(err)
	}
	a, err := m.Admit(ctx, "k", "Qwen-27B")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Warnings) != 2 {
		t.Fatalf("warnings: %v", a.Warnings)
	}
	a.Done(Units{"tokens_out": 500000}, 1.0) // overshoots both: allowed
	_, err = m.Admit(ctx, "k", "Qwen-27B")
	le := limitErr(t, err)
	if le.Limit != "quota:tokens_out/day" && le.Limit != "quota:cost/day:Qwen-27B" {
		t.Fatal(le.Limit)
	}
	if !le.Reset.Equal(time.Date(2026, 3, 11, 0, 0, 0, 0, time.UTC)) || !strings.Contains(le.Message, "00:00 UTC on 11 March 2026") {
		t.Fatalf("%+v", le)
	}
	// other target not matched by the cost quota, but tokens_out is global
	if _, err := m.Admit(ctx, "k", "Other"); err == nil {
		t.Fatal("global quota should apply")
	}
	// target-scoped quota only counts matching targets
	for i := 0; i < 4; i++ {
		if err := do("mount:comfyui", Units{"images": 1}, 0); err == nil {
			continue
		} else if i < 4 {
			// tokens_out day quota blocks everything today; move to next day
			c.add(12 * time.Hour)
			if err := do("mount:comfyui", Units{"images": 1}, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	// now 2026-03-11: day totals reset, month images accumulate
	for i := 0; i < 5; i++ {
		_ = do("mount:comfyui", Units{"images": 1}, 0)
	}
	_, err = m.Admit(ctx, "k", "mount:other")
	le = limitErr(t, err)
	if le.Limit != "quota:images/month:mount:*" || !strings.Contains(le.Message, "monthly allowance of 4 images") ||
		!strings.Contains(le.Message, "1 April 2026") {
		t.Fatalf("%+v", le)
	}
	// model targets are not covered by the mount quota
	if _, err := m.Admit(ctx, "k", "Qwen-27B"); err != nil {
		t.Fatal(err)
	}
}

func TestRollover(t *testing.T) {
	m, c, _ := setup(t)
	ctx := context.Background()
	c.set(time.Date(2026, 1, 31, 23, 59, 0, 0, time.UTC))
	m.SetLimits(ctx, "k", Limits{Quotas: []Quota{
		{Unit: "requests", Period: "day", Max: 1},
		{Unit: "requests", Period: "month", Max: 2},
	}})
	a, _ := m.Admit(ctx, "k", "m")
	a.Done(nil, 0)
	if _, err := m.Admit(ctx, "k", "m"); limitErr(t, err).Limit != "quota:requests/day" {
		t.Fatal("day quota")
	}
	c.add(2 * time.Minute) // Feb 1
	a, err := m.Admit(ctx, "k", "m")
	if err != nil {
		t.Fatal(err)
	}
	a.Done(nil, 0)
	c.add(24 * time.Hour) // Feb 2: new day, same month
	a, err = m.Admit(ctx, "k", "m")
	if err != nil {
		t.Fatal(err)
	}
	a.Done(nil, 0)
	c.add(24 * time.Hour) // Feb 3: month total 2 reached
	_, err = m.Admit(ctx, "k", "m")
	le := limitErr(t, err)
	if le.Limit != "quota:requests/month" {
		t.Fatalf("%+v", le)
	}
	c.set(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if _, err := m.Admit(ctx, "k", "m"); err != nil {
		t.Fatal(err)
	}
	tot, _ := m.Totals(ctx, "k")
	if tot["month"]["requests"] != 0 {
		t.Fatalf("%v", tot)
	}
}

func TestFlushReload(t *testing.T) {
	m, c, db := setup(t)
	ctx := context.Background()
	m.SetLimits(ctx, "k", Limits{Quotas: []Quota{{Unit: "tokens_in", Period: "day", Max: 100}}})
	for i := 0; i < 2; i++ {
		a, _ := m.Admit(ctx, "k", "m")
		a.Done(Units{"tokens_in": 40, "tokens_out": 5}, 0.25)
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ := m.Admit(ctx, "k", "m")
	a.Done(Units{"tokens_in": 40}, 0) // unflushed
	if _, err := m.Admit(ctx, "k", "m"); err == nil {
		t.Fatal("unflushed usage must count")
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := NewMeter(db, c.now)
	if _, err := m2.Admit(ctx, "k", "m"); limitErr(t, err).Limit != "quota:tokens_in/day" {
		t.Fatal("reload lost usage")
	}
	tot, _ := m2.Totals(ctx, "k")
	if tot["day"]["tokens_in"] != 120 || tot["day"]["requests"] != 3 || tot["day"]["cost"] != 0.5 {
		t.Fatalf("%v", tot)
	}
	rows, err := m2.Usage(ctx, "*", c.now().Add(-24*time.Hour), c.now())
	if err != nil || len(rows) != 4 {
		t.Fatalf("%v %v", rows, err)
	}
	for _, r := range rows {
		if !r.Day.Equal(time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)) || r.KeyID != "k" {
			t.Fatalf("%+v", r)
		}
	}
	if rows, _ := m2.Usage(ctx, "other", c.now(), c.now()); len(rows) != 0 {
		t.Fatal("key filter")
	}
}

func TestAnonymousAccountsRecordedNotLimited(t *testing.T) {
	m, _, _ := setup(t)
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		a, err := m.Admit(ctx, "", "m")
		if err != nil {
			t.Fatal(err)
		}
		a.Done(Units{"tokens_out": 10}, 0)
	}
	rows, _ := m.Usage(ctx, "", m.now().Add(-48*time.Hour), m.now())
	var n float64
	for _, r := range rows {
		if r.Unit == "tokens_out" {
			n += r.Amount
		}
	}
	if n != 500 {
		t.Fatalf("rows %v", rows)
	}
}

func TestAdmitNoDBAfterWarmup(t *testing.T) {
	m, _, db := setup(t)
	ctx := context.Background()
	m.SetLimits(ctx, "k", Limits{RPM: 100})
	a, _ := m.Admit(ctx, "k", "m")
	a.Done(nil, 0)
	db.Close() // any DB access from here would fail
	for i := 0; i < 5; i++ {
		a, err := m.Admit(ctx, "k", "m")
		if err != nil {
			t.Fatal(err)
		}
		a.Done(Units{"tokens_out": 1}, 0.1)
	}
}

func TestFlushFailureKeepsData(t *testing.T) {
	m, _, _ := setup(t)
	ctx := context.Background()
	a, _ := m.Admit(ctx, "k", "m")
	a.Done(Units{"tokens_out": 7}, 0)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.Flush(cctx); err == nil {
		t.Fatal("expected error")
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	tot, _ := m.Totals(ctx, "k")
	if tot["day"]["tokens_out"] != 7 {
		t.Fatalf("%v", tot)
	}
}

func TestRunFinalFlush(t *testing.T) {
	m, _, db := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	a, _ := m.Admit(ctx, "k", "m")
	a.Done(Units{"images": 2}, 0)
	cancel()
	<-done
	var n float64
	if err := db.QueryRow("SELECT amount FROM usage_daily WHERE key_id='k' AND unit='images'").Scan(&n); err != nil || n != 2 {
		t.Fatalf("%v %v", n, err)
	}
}

func TestConcurrencyRace(t *testing.T) {
	m, c, _ := setup(t)
	ctx := context.Background()
	const max = 5
	m.SetLimits(ctx, "k", Limits{Concurrent: max, RPM: 100000, Quotas: []Quota{{Unit: "requests", Period: "day", Max: 1e9}}})
	var cur, peak, ok, refused atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 64; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				key := "k"
				if g%4 == 0 {
					key = ""
				}
				a, err := m.Admit(ctx, key, "m")
				if err != nil {
					refused.Add(1)
					continue
				}
				if key == "k" {
					n := cur.Add(1)
					for {
						p := peak.Load()
						if n <= p || peak.CompareAndSwap(p, n) {
							break
						}
					}
					ok.Add(1)
					cur.Add(-1)
				}
				a.Done(Units{"tokens_out": 1}, 0.01)
				a.Done(Units{"tokens_out": 1}, 0.01)
				if i%50 == 0 {
					m.Flush(ctx)
					c.add(time.Second)
				}
			}
		}(g)
	}
	wg.Wait()
	if peak.Load() > max {
		t.Fatalf("peak %d", peak.Load())
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	tot, _ := m.Totals(ctx, "k")
	if int64(tot["day"]["requests"]) != ok.Load() || int64(tot["day"]["tokens_out"]) != ok.Load() {
		t.Fatalf("totals %v ok=%d", tot, ok.Load())
	}
}

func TestFmtAmount(t *testing.T) {
	for in, want := range map[float64]string{0: "0", 999: "999", 1000000: "1,000,000", 1.5: "1.50", 1234.5: "1,234.50"} {
		if got := fmtAmount(in); got != want {
			t.Errorf("%v: %s want %s", in, got, want)
		}
	}
}

func TestModelUnitsSplitCachedTokens(t *testing.T) {
	u := ModelUnits(100, 7, 80)
	if u[UnitTokensIn] != 20 || u[UnitTokensCached] != 80 || u[UnitTokensOut] != 7 {
		t.Fatalf("%v", u)
	}
	if u := ModelUnits(10, 1, 50); u[UnitTokensIn] != 0 || u[UnitTokensCached] != 10 {
		t.Fatalf("cached can't exceed the prompt: %v", u)
	}
	if _, ok := ModelUnits(10, 1, 0)[UnitTokensCached]; ok {
		t.Fatal("no cached tokens, no unit")
	}
	l := Limits{Quotas: []Quota{{Unit: UnitTokensCached, Period: "day", Max: 5}}}
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
	p := ModelPrices{"*": {UnitTokensIn: 1, UnitTokensCached: 0.1}}
	if got := p.Cost("m", u); got < 27.999 || got > 28.001 {
		t.Fatalf("priced separately: %v, want 20 + 80*0.1", got)
	}
}

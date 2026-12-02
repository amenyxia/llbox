package costs

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestHourlyFromWattsAndPrice(t *testing.T) {
	h := Hourly{Kind: KindOwn, WattsBusy: 450, WattsIdle: 60, KWhPrice: 0.30}
	if !near(h.Busy(), 0.135) || !near(h.Idle(), 0.018) {
		t.Fatalf("busy %v idle %v", h.Busy(), h.Idle())
	}
	if r := (Hourly{Kind: KindRent, PerHour: 1.5}); r.Busy() != 1.5 || r.Idle() != 0 {
		t.Fatalf("rent %v %v", r.Busy(), r.Idle())
	}
	if (Hourly{}).Set() || (Hourly{Kind: KindOwn, WattsBusy: 100}).Set() {
		t.Fatal("nothing to pay is not a cost")
	}
	for _, bad := range []Hourly{{Kind: "x"}, {Kind: KindRent, PerHour: -1}, {Kind: KindOwn, KWhPrice: math.NaN()}, {Kind: KindOwn, WattsBusy: math.Inf(1)}} {
		if bad.Validate() == nil {
			t.Fatalf("%+v should be refused", bad)
		}
	}
}

func TestPerMillionMath(t *testing.T) {
	// $3.60/h at 100 tok/s: 360000 tokens an hour, so $10 per million.
	if v, ok := PerMillion(3.6, 100); !ok || !near(v, 10) {
		t.Fatalf("got %v %v", v, ok)
	}
	for _, c := range [][2]float64{{3.6, 0}, {3.6, -1}, {0, 100}, {-1, 100}, {3.6, math.NaN()}, {math.Inf(1), 100}, {3.6, math.Inf(1)}} {
		if v, ok := PerMillion(c[0], c[1]); ok || v != 0 {
			t.Fatalf("PerMillion(%v, %v) = %v %v, want no estimate", c[0], c[1], v, ok)
		}
	}
}

func TestComputeLeavesOutWhatItCannotKnow(t *testing.T) {
	h := Hourly{Kind: KindRent, PerHour: 3.6}
	e := Compute(h, Speed{PP: 1000, TG: 100})
	if e.In == nil || e.Out == nil || e.Cached == nil || !near(*e.In, 1) || !near(*e.Out, 10) || !near(*e.Cached, 0.01) {
		t.Fatalf("%+v", e)
	}
	if e := Compute(h, Speed{TG: 100}); e.In != nil || e.Cached != nil || e.Out == nil {
		t.Fatalf("no prompt speed: %+v", e)
	}
	if e := Compute(h, Speed{}); e.In != nil || e.Out != nil || e.Cached != nil {
		t.Fatalf("no speed at all: %+v", e)
	}
	if e := Compute(Hourly{}, Speed{PP: 1000, TG: 100}); e.In != nil || e.Out != nil {
		t.Fatalf("no cost: %+v", e)
	}
}

func TestSourceChoice(t *testing.T) {
	bench := &Benchmark{PP: 500, TG: 50, At: 123}
	few := &Measured{PP: 900, TG: 90, PPN: MinRequests - 1, TGN: MinRequests - 1}
	if s := Choose(few, bench); s.PP != 500 || s.TG != 50 || s.PPSource != SourceBenchmark || s.TGSource != SourceBenchmark || s.BenchmarkAt != 123 {
		t.Fatalf("too few measured requests should fall back to the benchmark: %+v", s)
	}
	many := &Measured{PP: 900, TG: 90, PPN: MinRequests, TGN: MinRequests + 3}
	if s := Choose(many, bench); s.PP != 900 || s.TG != 90 || s.PPSource != SourceMeasured || s.TGRequests != MinRequests+3 {
		t.Fatalf("enough measured requests win: %+v", s)
	}
	mixed := &Measured{PP: 900, TG: 90, PPN: MinRequests, TGN: 1}
	if s := Choose(mixed, bench); s.PPSource != SourceMeasured || s.TGSource != SourceBenchmark || s.TG != 50 {
		t.Fatalf("each speed is chosen on its own: %+v", s)
	}
	if s := Choose(few, nil); s.PP != 0 || s.TG != 0 || s.PPSource != "" {
		t.Fatalf("nothing known: %+v", s)
	}
	if s := Choose(nil, &Benchmark{TG: 10}); s.PP != 0 || s.TG != 10 {
		t.Fatalf("a benchmark with only generation speed: %+v", s)
	}
}

func TestPeriod(t *testing.T) {
	rent := Hourly{Kind: KindRent, PerHour: 2}
	est, run := Period(rent, 10, 3600*4)
	if !near(est, 8) || !near(run, 20) {
		t.Fatalf("rent: %v %v", est, run)
	}
	own := Hourly{Kind: KindOwn, WattsBusy: 500, WattsIdle: 50, KWhPrice: 0.2}
	est, run = Period(own, 10, 3600*4)
	if !near(est, 4*0.1) || !near(run, 6*0.01) {
		t.Fatalf("own: %v %v", est, run)
	}
	if est, run = Period(rent, 1, 3600*5); !near(est, 2) || !near(run, 2) {
		t.Fatalf("busy longer than the period is capped: %v %v", est, run)
	}
	if est, run = Period(Hourly{}, 10, 100); est != 0 || run != 0 {
		t.Fatal("no cost set")
	}
}

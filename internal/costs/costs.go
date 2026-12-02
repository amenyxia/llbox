// Package costs works out what running a model costs (DESIGN §8, "Cost
// estimates"): a computer's hourly cost, how fast a model runs on it, and
// from those the price per million tokens. It is plain arithmetic with no
// storage, so it is easy to test.
package costs

import (
	"errors"
	"math"
)

// Ways to pay for a computer.
const (
	KindRent = "rent" // "I pay per hour"
	KindOwn  = "own"  // "My own hardware": electricity
)

// MinRequests is how many measured requests a model needs on a computer
// before the measured average is trusted over a benchmark.
const MinRequests = 5

// MeasureDays is how far back measured averages look.
const MeasureDays = 7

// CachedFraction is the share of the input price a cached prompt token is
// estimated at: the engine reuses its work, so it costs almost nothing.
const CachedFraction = 0.01

// Hourly is what one computer costs per hour.
type Hourly struct {
	Kind string `json:"kind"` // rent | own
	// Rent: the provider's price per hour.
	PerHour float64 `json:"per_hour,omitempty"`
	// Own: power draw while working and (optional) while idle, and the
	// electricity price per kWh.
	WattsBusy float64 `json:"watts_busy,omitempty"`
	WattsIdle float64 `json:"watts_idle,omitempty"`
	KWhPrice  float64 `json:"kwh_price,omitempty"`
}

// Validate checks the numbers are sane.
func (h Hourly) Validate() error {
	bad := func(v float64) bool { return v < 0 || math.IsNaN(v) || math.IsInf(v, 0) }
	switch h.Kind {
	case KindRent:
		if bad(h.PerHour) {
			return errors.New("the hourly price must be zero or more")
		}
	case KindOwn:
		if bad(h.WattsBusy) || bad(h.WattsIdle) || bad(h.KWhPrice) {
			return errors.New("watts and the electricity price must be zero or more")
		}
	default:
		return errors.New(`kind must be "rent" or "own"`)
	}
	return nil
}

// Busy is the cost of one hour of work.
func (h Hourly) Busy() float64 {
	if h.Kind == KindOwn {
		return h.WattsBusy / 1000 * h.KWhPrice
	}
	return h.PerHour
}

// Idle is the cost of one hour of doing nothing: the electricity an idle
// own computer draws. A rented computer's whole price is its running cost, so
// its idle share is not separate.
func (h Hourly) Idle() float64 {
	if h.Kind == KindOwn {
		return h.WattsIdle / 1000 * h.KWhPrice
	}
	return 0
}

// Set is false when nothing is configured.
func (h Hourly) Set() bool { return h.Kind != "" && (h.Busy() > 0 || h.Idle() > 0) }

// Speed sources.
const (
	SourceMeasured  = "measured"
	SourceBenchmark = "benchmark"
)

// Measured is a model's average speed on a computer from real requests.
type Measured struct {
	PP, TG     float64 // tokens per second
	PPN, TGN   int64   // requests each average is made of
	Requests   int64
	SinceHours int // how far back it looks
}

// Benchmark is the latest prompt-tester run of a model on a computer.
type Benchmark struct {
	PP        float64 `json:"pp"` // tokens per second
	TG        float64 `json:"tg"`
	At        int64   `json:"at"` // Unix ms
	TokensIn  int64   `json:"tokens_in,omitempty"`
	TokensOut int64   `json:"tokens_out,omitempty"`
}

// Speed is the speed an estimate is based on, with where each number came
// from.
type Speed struct {
	PP, TG             float64
	PPSource, TGSource string // measured | benchmark | "" (unknown)
	PPRequests         int64  // measured: requests behind the number
	TGRequests         int64
	BenchmarkAt        int64 // benchmark: when it ran (Unix ms)
}

// Choose picks the speed: the measured average when it is made of at least
// MinRequests requests, otherwise the latest benchmark, otherwise unknown.
// Each of the two speeds is chosen on its own.
func Choose(m *Measured, b *Benchmark) Speed {
	var s Speed
	if m != nil && m.PP > 0 && m.PPN >= MinRequests {
		s.PP, s.PPSource, s.PPRequests = m.PP, SourceMeasured, m.PPN
	} else if b != nil && b.PP > 0 {
		s.PP, s.PPSource, s.BenchmarkAt = b.PP, SourceBenchmark, b.At
	}
	if m != nil && m.TG > 0 && m.TGN >= MinRequests {
		s.TG, s.TGSource, s.TGRequests = m.TG, SourceMeasured, m.TGN
	} else if b != nil && b.TG > 0 {
		s.TG, s.TGSource = b.TG, SourceBenchmark
		s.BenchmarkAt = b.At
	}
	return s
}

// PerMillion is the cost of a million tokens at tokensPerSec on a computer
// that costs hourly per hour: hourly / (tok/s × 3600) × 1e6. ok is false when
// there is no usable speed or no cost, instead of dividing by zero.
func PerMillion(hourly, tokensPerSec float64) (cost float64, ok bool) {
	if !(tokensPerSec > 0) || math.IsInf(tokensPerSec, 0) || !(hourly > 0) || math.IsInf(hourly, 0) {
		return 0, false
	}
	return hourly / (tokensPerSec * 3600) * 1e6, true
}

// Estimate is the cost per million tokens of a model on a computer.
type Estimate struct {
	In     *float64 `json:"per_million_in,omitempty"`
	Out    *float64 `json:"per_million_out,omitempty"`
	Cached *float64 `json:"per_million_cached,omitempty"`
}

// Compute estimates the cost per million input, output and cached input
// tokens. A missing speed or cost leaves that figure out.
func Compute(h Hourly, s Speed) Estimate {
	var e Estimate
	busy := h.Busy()
	if v, ok := PerMillion(busy, s.PP); ok {
		e.In = &v
		c := v * CachedFraction
		e.Cached = &c
	}
	if v, ok := PerMillion(busy, s.TG); ok {
		e.Out = &v
	}
	return e
}

// ModelEstimate is one model on one computer: its speed, where the speed
// came from, and what a million tokens cost.
type ModelEstimate struct {
	Model        string `json:"model"`
	Computer     string `json:"computer"`
	ComputerName string `json:"computer_name"`

	PP          float64 `json:"pp_per_sec,omitempty"`
	TG          float64 `json:"tg_per_sec,omitempty"`
	PPSource    string  `json:"pp_source,omitempty"`
	TGSource    string  `json:"tg_source,omitempty"`
	PPRequests  int64   `json:"pp_requests,omitempty"`
	TGRequests  int64   `json:"tg_requests,omitempty"`
	BenchmarkAt int64   `json:"benchmark_at,omitempty"`

	// PerHour is the computer's cost of an hour of work (0 = not set).
	PerHour float64 `json:"per_hour"`
	Estimate
	// Reason says why there is no (complete) estimate.
	Reason string `json:"reason,omitempty"`
}

// Report is GET /api/v2/costs/estimates.
type Report struct {
	Currency       string          `json:"currency"`
	Estimates      []ModelEstimate `json:"estimates"`
	CachedFraction float64         `json:"cached_fraction"`
	MeasureDays    int             `json:"measure_days"`
	MinRequests    int             `json:"min_requests"`
	Note           string          `json:"note"`
}

// ReportNote is shown with every estimate.
const ReportNote = "An estimate, not a bill. It assumes one request at a time; engines that batch several requests together cost less per token."

// ComputerCost is what one computer cost over a period.
type ComputerCost struct {
	Computer    string  `json:"computer"`
	Name        string  `json:"name"`
	Hourly      *Hourly `json:"hourly,omitempty"`
	PerHour     float64 `json:"per_hour"`
	BusySeconds float64 `json:"busy_seconds"`
	// Estimated is what the busy time cost.
	Estimated float64 `json:"estimated"`
	// Running is what the computer costs whether busy or not: the whole
	// price of a rented computer, or the idle electricity of your own.
	Running float64 `json:"running"`
}

// Summary is GET /api/v2/costs/summary.
type Summary struct {
	Currency  string         `json:"currency"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	Hours     float64        `json:"hours"`
	Computers []ComputerCost `json:"computers"`
	Estimated float64        `json:"estimated"`
	Running   float64        `json:"running"`
}

// Period works out a computer's cost over hours hours of which it was busy
// for busySeconds.
func Period(h Hourly, hours, busySeconds float64) (estimated, running float64) {
	if !h.Set() || hours < 0 {
		return 0, 0
	}
	busyH := math.Min(busySeconds/3600, hours)
	estimated = busyH * h.Busy()
	switch h.Kind {
	case KindRent:
		running = hours * h.PerHour
	case KindOwn:
		running = (hours - busyH) * h.Idle()
	}
	return estimated, running
}

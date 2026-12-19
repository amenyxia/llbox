package gateway

import (
	"math"
	"sort"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/protocol"
)

// ewma weight for the newest sample.
const alpha = 0.2

// Stat is one target's rolling statistics.
type Stat struct {
	Target    string `json:"target"`
	Requests  int64  `json:"requests"`
	Errors    int64  `json:"errors"`
	TokensIn  int64  `json:"tokens_in"`
	TokensOut int64  `json:"tokens_out"`
	// Smoothed (EWMA) per-request figures; zero until a sample exists.
	LatencyMS    float64   `json:"latency_ms"`
	TTFTMS       float64   `json:"ttft_ms,omitempty"`
	PromptPerSec float64   `json:"prompt_per_sec,omitempty"` // PP tok/s
	GenPerSec    float64   `json:"gen_per_sec,omitempty"`    // TG tok/s
	Last         time.Time `json:"last"`
}

// Bucket is what one computer served for one target in one hour: sums and
// counts, so buckets of any hours and computers merge into correct averages.
// Computer "" is this node.
type Bucket struct {
	Hour     int64 // Unix time / 3600
	Computer string
	Target   string

	Requests, Errors                int64
	TokensIn, TokensOut, TokensCach int64
	LatencyMS                       float64 // sum over answered requests
	LatencyN                        int64
	TTFTMS                          float64
	TTFTN                           int64
	PPSum, TGSum                    float64 // sums of tok/s per request
	PPN, TGN                        int64
	BusySeconds                     float64 // sum of request durations
}

type bucketKey struct {
	hour             int64
	computer, target string
}

// Metrics aggregates request statistics per target, and per hour for the
// rollups the mesh shares.
type Metrics struct {
	mu    sync.Mutex
	m     map[string]*Stat
	hours map[bucketKey]*Bucket
	now   func() time.Time
}

// NewMetrics returns empty metrics.
func NewMetrics() *Metrics {
	return &Metrics{m: map[string]*Stat{}, hours: map[bucketKey]*Bucket{}, now: time.Now}
}

// SetClock replaces the clock (tests).
func (m *Metrics) SetClock(now func() time.Time) { m.now = now }

// CloseHours removes and returns the buckets of hours that are over at now;
// the caller writes them down, once.
func (m *Metrics) CloseHours() []Bucket { return m.take(false) }

// TakeAll removes and returns every bucket, including the hour in progress
// (for shutdown).
func (m *Metrics) TakeAll() []Bucket { return m.take(true) }

func (m *Metrics) take(all bool) []Bucket {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.now().Unix() / 3600
	var out []Bucket
	for k, b := range m.hours {
		if all || k.hour < cur {
			out = append(out, *b)
			delete(m.hours, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Hour != out[j].Hour {
			return out[i].Hour < out[j].Hour
		}
		if out[i].Computer != out[j].Computer {
			return out[i].Computer < out[j].Computer
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// Live returns a copy of the hours not yet closed (the hour in progress).
func (m *Metrics) Live() []Bucket {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Bucket, 0, len(m.hours))
	for _, b := range m.hours {
		out = append(out, *b)
	}
	return out
}

func validRate(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func ewma(old, v float64, first bool) float64 {
	if first || old == 0 {
		return v
	}
	return old*(1-alpha) + v*alpha
}

// Record adds one finished request served here.
func (m *Metrics) Record(target string, status int, st protocol.Stats) {
	m.RecordOn("", target, status, st)
}

// RecordOn adds one finished request served by computer ("" = this node;
// otherwise a worker this node forwarded it to).
func (m *Metrics) RecordOn(computer, target string, status int, st protocol.Stats) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bucket(computer, target, status, st)
	s := m.m[target]
	if s == nil {
		s = &Stat{Target: target}
		m.m[target] = s
	}
	first := s.Requests == 0
	s.Requests++
	s.Last = time.Now()
	if status >= 400 || st.Error != "" {
		s.Errors++
		return
	}
	s.TokensIn += st.TokensIn
	s.TokensOut += st.TokensOut
	s.LatencyMS = ewma(s.LatencyMS, float64(st.Duration.Milliseconds()), first)
	if st.TokensOut > 0 && st.TTFT > 0 && st.TTFT < st.Duration {
		s.TTFTMS = ewma(s.TTFTMS, float64(st.TTFT.Milliseconds()), s.TTFTMS == 0)
	}
	if validRate(st.PromptPerSec) {
		s.PromptPerSec = ewma(s.PromptPerSec, st.PromptPerSec, s.PromptPerSec == 0)
	}
	if validRate(st.GenPerSec) {
		s.GenPerSec = ewma(s.GenPerSec, st.GenPerSec, s.GenPerSec == 0)
	}
}

// Snapshot returns all targets' statistics, sorted by target.
func (m *Metrics) Snapshot() []Stat {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Stat, 0, len(m.m))
	for _, s := range m.m {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Target < out[j].Target })
	return out
}

// bucket adds the request to its hour.
func (m *Metrics) bucket(computer, target string, status int, st protocol.Stats) {
	hour := m.now().Unix() / 3600
	k := bucketKey{hour, computer, target}
	b := m.hours[k]
	if b == nil {
		b = &Bucket{Hour: hour, Computer: computer, Target: target}
		m.hours[k] = b
	}
	b.Requests++
	b.BusySeconds += st.Duration.Seconds()
	if status >= 400 || st.Error != "" {
		b.Errors++
		return
	}
	b.TokensIn += st.TokensIn
	b.TokensOut += st.TokensOut
	b.TokensCach += st.CachedIn
	b.LatencyMS += float64(st.Duration.Milliseconds())
	b.LatencyN++
	if st.TokensOut > 0 && st.TTFT > 0 && st.TTFT < st.Duration {
		b.TTFTMS += float64(st.TTFT.Milliseconds())
		b.TTFTN++
	}
	if validRate(st.PromptPerSec) {
		w := st.TokensIn - st.CachedIn
		if w <= 0 {
			w = 1
		}
		b.PPSum += st.PromptPerSec * float64(w)
		b.PPN += w
	}
	if validRate(st.GenPerSec) {
		w := st.TokensOut
		if w <= 0 {
			w = 1
		}
		b.TGSum += st.GenPerSec * float64(w)
		b.TGN += w
	}
}

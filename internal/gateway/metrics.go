package gateway

import (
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

// Metrics aggregates request statistics per target.
type Metrics struct {
	mu sync.Mutex
	m  map[string]*Stat
}

// NewMetrics returns empty metrics.
func NewMetrics() *Metrics { return &Metrics{m: map[string]*Stat{}} }

func ewma(old, v float64, first bool) float64 {
	if first || old == 0 {
		return v
	}
	return old*(1-alpha) + v*alpha
}

// Record adds one finished request.
func (m *Metrics) Record(target string, status int, st protocol.Stats) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	if st.PromptPerSec > 0 {
		s.PromptPerSec = ewma(s.PromptPerSec, st.PromptPerSec, s.PromptPerSec == 0)
	}
	if st.GenPerSec > 0 {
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

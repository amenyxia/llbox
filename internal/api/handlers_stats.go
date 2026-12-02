package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/mesh"
)

// Computer is one computer of the group, as the usage and statistics pages
// show it. AsOf is when its shared numbers (usage counts) were last current
// here, directly or through other computers (Unix ms; 0 = never).
type Computer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Self     bool   `json:"self,omitempty"`
	Role     string `json:"role"`
	Removed  bool   `json:"removed,omitempty"`
	Online   bool   `json:"online"`
	LastSeen int64  `json:"last_seen,omitempty"`
	AsOf     int64  `json:"as_of,omitempty"`
}

func (a *API) statsRoutes() {
	if a.d.RequestStats != nil {
		a.handle("GET /api/v2/stats/requests", "stats.requests", auth.ModelsRead, a.requestStats)
	}
}

func (a *API) requestStats(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	res, err := a.d.RequestStats(r.Context(), hours, r.URL.Query().Get("computer"))
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// StatRow is request statistics added up over some hours and computers.
// Averages are worked out from sums and counts, so they are right however
// many computers and hours went in.
type StatRow struct {
	Requests     int64   `json:"requests"`
	Errors       int64   `json:"errors"`
	TokensIn     int64   `json:"tokens_in"`
	TokensOut    int64   `json:"tokens_out"`
	TokensCached int64   `json:"tokens_cached"`
	LatencyMS    float64 `json:"latency_ms"`
	TTFTMS       float64 `json:"ttft_ms"`
	PromptPerSec float64 `json:"prompt_per_sec"`
	GenPerSec    float64 `json:"gen_per_sec"`
	BusySeconds  float64 `json:"busy_seconds"`
}

func statRow(r mesh.Rollup) StatRow {
	s := StatRow{Requests: r.Requests, Errors: r.Errors, TokensIn: r.TokensIn, TokensOut: r.TokensOut,
		TokensCached: r.TokensCached, BusySeconds: r.BusySeconds}
	if r.LatencyN > 0 {
		s.LatencyMS = r.LatencyMS / float64(r.LatencyN)
	}
	if r.TTFTN > 0 {
		s.TTFTMS = r.TTFTMS / float64(r.TTFTN)
	}
	if r.PPN > 0 {
		s.PromptPerSec = r.PPSum / float64(r.PPN)
	}
	if r.TGN > 0 {
		s.GenPerSec = r.TGSum / float64(r.TGN)
	}
	return s
}

// TargetStats is one model or app's statistics, in total and per computer.
type TargetStats struct {
	Target string `json:"target"`
	StatRow
	Computers []ComputerStats `json:"computers"`
}

// ComputerStats is what one computer served of a target.
type ComputerStats struct {
	Computer string `json:"computer"`
	Name     string `json:"name"`
	StatRow
}

// HourStats is one hour's totals, for the chart.
type HourStats struct {
	Hour      int64 `json:"hour"` // Unix seconds, start of the hour
	Requests  int64 `json:"requests"`
	Errors    int64 `json:"errors"`
	TokensIn  int64 `json:"tokens_in"`
	TokensOut int64 `json:"tokens_out"`
}

// RequestStats is GET /api/v2/stats/requests.
type RequestStats struct {
	Hours     int           `json:"hours"`
	Computer  string        `json:"computer"` // "all", or one computer's id
	Now       int64         `json:"now"`
	Computers []Computer    `json:"computers"`
	Targets   []TargetStats `json:"targets"`
	Series    []HourStats   `json:"series"`
}

// BuildRequestStats adds rollups up per target, per computer and per hour.
func BuildRequestStats(rolls []mesh.Rollup, hours int, computer string, computers []Computer) RequestStats {
	names := map[string]string{}
	for _, c := range computers {
		names[c.ID] = c.Name
	}
	type tk struct{ target, computer string }
	byTarget := map[string]*mesh.Rollup{}
	byPair := map[tk]*mesh.Rollup{}
	byHour := map[int64]*HourStats{}
	for _, r := range rolls {
		t := byTarget[r.Target]
		if t == nil {
			t = &mesh.Rollup{}
			byTarget[r.Target] = t
		}
		t.Add(r)
		k := tk{r.Target, r.Computer}
		p := byPair[k]
		if p == nil {
			p = &mesh.Rollup{}
			byPair[k] = p
		}
		p.Add(r)
		h := byHour[r.Hour]
		if h == nil {
			h = &HourStats{Hour: r.Hour * 3600}
			byHour[r.Hour] = h
		}
		h.Requests += r.Requests
		h.Errors += r.Errors
		h.TokensIn += r.TokensIn
		h.TokensOut += r.TokensOut
	}
	out := RequestStats{Hours: hours, Computer: computer, Now: time.Now().UnixMilli(), Computers: computers,
		Targets: []TargetStats{}, Series: []HourStats{}}
	if out.Computer == "" {
		out.Computer = "all"
	}
	for target, t := range byTarget {
		ts := TargetStats{Target: target, StatRow: statRow(*t), Computers: []ComputerStats{}}
		for k, p := range byPair {
			if k.target != target {
				continue
			}
			name := names[k.computer]
			if name == "" {
				name = k.computer
			}
			ts.Computers = append(ts.Computers, ComputerStats{Computer: k.computer, Name: name, StatRow: statRow(*p)})
		}
		sort.Slice(ts.Computers, func(i, j int) bool { return ts.Computers[i].Name < ts.Computers[j].Name })
		out.Targets = append(out.Targets, ts)
	}
	sort.Slice(out.Targets, func(i, j int) bool {
		if out.Targets[i].Requests != out.Targets[j].Requests {
			return out.Targets[i].Requests > out.Targets[j].Requests
		}
		return out.Targets[i].Target < out.Targets[j].Target
	})
	for _, h := range byHour {
		out.Series = append(out.Series, *h)
	}
	sort.Slice(out.Series, func(i, j int) bool { return out.Series[i].Hour < out.Series[j].Hour })
	return out
}

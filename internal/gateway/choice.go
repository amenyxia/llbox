package gateway

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/protocol"
)

// Routing choice (DESIGN §8): "<name>:cheap" and "<name>:fast" on a plain
// model name ask for the cheapest or the fastest computer instead of the
// usual "loaded first, then least busy". The suffix is the last segment of a
// plain name; a computer prefix always wins over it ("d:qwen:cheap" is the
// model "qwen:cheap" on d), and a model somebody really serves under such a
// name is used as named.
const (
	ChoiceCheap = "cheap"
	ChoiceFast  = "fast"
)

// SplitChoice splits "name:cheap" / "name:fast" into the plain name and the
// choice. It knows nothing about computer prefixes: callers check those first.
func SplitChoice(requested string) (name, choice string) {
	for _, c := range []string{ChoiceCheap, ChoiceFast} {
		if n, ok := strings.CutSuffix(requested, ":"+c); ok && n != "" {
			return n, c
		}
	}
	return requested, ""
}

// Host is one computer that can serve a model, with how ready it is.
type Host struct {
	Computer Computer
	Loaded   bool // the model is loaded there now
	Busy     int  // requests in flight to that model there
}

// Chooser is what a Remote offers to rank computers for a choice.
type Chooser interface {
	// Hosts lists every computer, this one (when local) and workers included,
	// that serves model over proto and that allow accepts.
	Hosts(ctx context.Context, model, proto string, local bool, allow func(Computer) bool) []Host
}

// ModelFacts is what is known about a model on one computer, for ranking.
type ModelFacts struct {
	// OutPerMillion and InPerMillion are the price of a million output and
	// input tokens: the computer's own price for the model, else the cost
	// estimate; nil = unknown.
	OutPerMillion, InPerMillion *float64
	// TG is the measured (else benchmarked) generation speed, tokens per
	// second; 0 = unknown.
	TG float64
}

func (f ModelFacts) priced() bool { return f.OutPerMillion != nil || f.InPerMillion != nil }

// unloadedPenalty is how much of its speed a computer keeps when the model
// isn't loaded there yet: it has to load first, so it is ranked as if 20%
// slower.
const unloadedPenalty = 0.8

// normalLess is the ordinary routing order: loaded first, then least busy,
// then this computer, members before workers, then by name.
func normalLess(a, b Host) bool {
	if a.Loaded != b.Loaded {
		return a.Loaded
	}
	if a.Busy != b.Busy {
		return a.Busy < b.Busy
	}
	if a.Computer.Self != b.Computer.Self {
		return a.Computer.Self
	}
	if a.Computer.Worker != b.Computer.Worker {
		return !a.Computer.Worker
	}
	return a.Computer.Name < b.Computer.Name
}

func pricePart(p *float64) float64 {
	if p == nil {
		return math.Inf(1)
	}
	return *p
}

// rankHosts orders hosts for a choice, best first. Ties and missing data keep
// the normal order. Cheap: lowest price per million output tokens, then
// input; computers without a price or an estimate come after all priced ones.
// Fast: highest generation speed divided by 1 + requests in flight, with
// unloaded computers at unloadedPenalty of their speed; computers with no
// known speed come after those that have one.
func rankHosts(hosts []Host, facts map[string]ModelFacts, choice string) []Host {
	out := append([]Host(nil), hosts...)
	sort.SliceStable(out, func(i, j int) bool { return normalLess(out[i], out[j]) })
	f := func(h Host) ModelFacts { return facts[h.Computer.ID] }
	switch choice {
	case ChoiceCheap:
		sort.SliceStable(out, func(i, j int) bool {
			a, b := f(out[i]), f(out[j])
			if a.priced() != b.priced() {
				return a.priced()
			}
			if !a.priced() {
				return false
			}
			if x, y := pricePart(a.OutPerMillion), pricePart(b.OutPerMillion); x != y {
				return x < y
			}
			return pricePart(a.InPerMillion) < pricePart(b.InPerMillion)
		})
	case ChoiceFast:
		score := func(h Host) float64 {
			s := f(h).TG / float64(1+h.Busy)
			if !h.Loaded {
				s *= unloadedPenalty
			}
			return s
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := f(out[i]).TG > 0, f(out[j]).TG > 0
			if a != b {
				return a
			}
			if !a {
				return false
			}
			return score(out[i]) > score(out[j])
		})
	}
	return out
}

// costsOn says whether the suffixes do anything: the costs feature is on for
// the server. Without the hook they don't.
func (g *Gateway) costsOn(ctx context.Context) bool {
	return g.d.CostsOn != nil && g.d.CostsOn(ctx)
}

// servedAs reports whether some computer really serves a model called name.
func (g *Gateway) servedAs(ctx context.Context, name string) bool {
	if _, ok := g.routes.model(ctx, name); ok {
		return true
	}
	if g.d.Remote != nil {
		for _, h := range g.d.Remote.Models(ctx) {
			if h.Route.Model == name {
				return true
			}
		}
	}
	return false
}

// failoverWriter holds back a failed answer (502, 503 or 504 before anything
// was sent on) so the next computer can be tried; anything else passes
// through at once, headers first.
type failoverWriter struct {
	w      http.ResponseWriter
	h      http.Header
	failed bool
	sent   bool
}

func newFailoverWriter(w http.ResponseWriter) *failoverWriter {
	return &failoverWriter{w: w, h: http.Header{}}
}

func (f *failoverWriter) Header() http.Header { return f.h }

func (f *failoverWriter) WriteHeader(code int) {
	if f.sent || f.failed {
		return
	}
	if code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout {
		f.failed = true
		return
	}
	f.sent = true
	dst := f.w.Header()
	for k, v := range f.h {
		dst[k] = v
	}
	f.w.WriteHeader(code)
}

func (f *failoverWriter) Write(b []byte) (int, error) {
	if !f.sent && !f.failed {
		f.WriteHeader(http.StatusOK)
	}
	if f.failed {
		return len(b), nil
	}
	return f.w.Write(b)
}

func (f *failoverWriter) Flush() {
	if f.sent {
		if fl, ok := f.w.(http.Flusher); ok {
			fl.Flush()
		}
	}
}

func (f *failoverWriter) Unwrap() http.ResponseWriter { return f.w }

// serveChosen serves a request that asked for the cheapest or fastest
// computer. Candidates are the computers the key may use that serve the model
// (permission comes first), this one and workers included: asking for the
// cheapest or fastest is an explicit choice, so a worker is not held back
// behind members the way it is for a plain name. They are tried best first;
// a computer that can't be reached or can't load the model hands over to the
// next. It returns false, answering nothing, when the remote can't rank or
// nobody serves the model, and the normal routing carries on.
func (g *Gateway) serveChosen(w http.ResponseWriter, r *http.Request, proto string, p *auth.Principal, dir Directory, plain, choice string, route *protocol.Route, body []byte, mr ModelRoute, local bool) bool {
	ch, ok := g.d.Remote.(Chooser)
	if !ok {
		return false
	}
	ctx := r.Context()
	allow := func(c Computer) bool { return g.allowed(p, dir, c, plain, proto) }
	hosts := ch.Hosts(ctx, plain, proto, local, allow)
	if len(hosts) == 0 {
		return false
	}
	var facts map[string]ModelFacts
	if g.d.Facts != nil {
		facts = g.d.Facts(ctx, plain)
	}
	ranked := rankHosts(hosts, facts, choice)
	for i, h := range ranked {
		last := i == len(ranked)-1
		if h.Computer.Self {
			if g.serveLocal(w, r, proto, p, route, mr, !last) {
				return true
			}
			continue
		}
		if last {
			g.forwardModel(w, r, h.Computer.ID, proto, route, body, p)
			return true
		}
		fw := newFailoverWriter(w)
		g.forwardModel(fw, r, h.Computer.ID, proto, route, body, p)
		if !fw.failed {
			return true
		}
	}
	return true
}

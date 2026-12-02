package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
)

func TestSplitChoice(t *testing.T) {
	for _, tc := range []struct{ in, name, choice string }{
		{"qwen3:8b:fast", "qwen3:8b", "fast"},
		{"qwen3:8b:cheap", "qwen3:8b", "cheap"},
		{"gemma:cheap", "gemma", "cheap"},
		{"gemma", "gemma", ""},
		{"qwen3:8b", "qwen3:8b", ""}, // an Ollama tag
		{"llama3:fastest", "llama3:fastest", ""},
		{"gemma:Fast", "gemma:Fast", ""}, // lower case only
		{":fast", ":fast", ""},           // nothing to ask for
		{"fast", "fast", ""},
		{"a:fast:cheap", "a:fast", "cheap"}, // only the last segment
		{"gemma:fast:", "gemma:fast:", ""},
	} {
		name, choice := SplitChoice(tc.in)
		if name != tc.name || choice != tc.choice {
			t.Errorf("SplitChoice(%q) = %q, %q; want %q, %q", tc.in, name, choice, tc.name, tc.choice)
		}
	}
}

func f64(v float64) *float64 { return &v }

func TestRankHosts(t *testing.T) {
	host := func(id string, loaded bool, busy int) Host {
		return Host{Computer: Computer{ID: id, Name: id}, Loaded: loaded, Busy: busy}
	}
	ids := func(hs []Host) string {
		var out []string
		for _, h := range hs {
			out = append(out, h.Computer.ID)
		}
		return strings.Join(out, ",")
	}
	hosts := []Host{host("a", true, 0), host("b", false, 0), host("c", false, 0), host("d", false, 0)}
	// cheap: lowest output price first, input breaks ties, unpriced last in the normal order.
	facts := map[string]ModelFacts{
		"a": {OutPerMillion: f64(5), InPerMillion: f64(1)},
		"b": {OutPerMillion: f64(2), InPerMillion: f64(9)},
		"c": {OutPerMillion: f64(2), InPerMillion: f64(3)},
	}
	if got := ids(rankHosts(hosts, facts, ChoiceCheap)); got != "c,b,a,d" {
		t.Errorf("cheap: %s", got)
	}
	// Nothing known: the normal order (loaded first).
	if got := ids(rankHosts(hosts, nil, ChoiceCheap)); got != "a,b,c,d" {
		t.Errorf("cheap, nothing known: %s", got)
	}
	// A price of zero is a price (free beats everything).
	facts["d"] = ModelFacts{OutPerMillion: f64(0)}
	if got := ids(rankHosts(hosts, facts, ChoiceCheap)); got != "d,c,b,a" {
		t.Errorf("cheap with a free one: %s", got)
	}
	// fast: speed over 1 + busy; unloaded counts for 80%.
	fast := map[string]ModelFacts{"a": {TG: 50}, "b": {TG: 100}, "c": {TG: 40}}
	if got := ids(rankHosts(hosts, fast, ChoiceFast)); got != "b,a,c,d" { // b: 100*0.8=80 > a: 50
		t.Errorf("fast: %s", got)
	}
	busy := []Host{host("a", true, 3), host("b", true, 0), host("c", true, 1)}
	fast = map[string]ModelFacts{"a": {TG: 100}, "b": {TG: 30}, "c": {TG: 70}} // 25, 30, 35
	if got := ids(rankHosts(busy, fast, ChoiceFast)); got != "c,b,a" {
		t.Errorf("fast weighed by busy: %s", got)
	}
	// Unloaded one that is much faster still wins; barely faster doesn't.
	mixed := []Host{host("a", true, 0), host("b", false, 0)}
	if got := ids(rankHosts(mixed, map[string]ModelFacts{"a": {TG: 50}, "b": {TG: 70}}, ChoiceFast)); got != "b,a" {
		t.Errorf("much faster unloaded: %s", got)
	}
	if got := ids(rankHosts(mixed, map[string]ModelFacts{"a": {TG: 50}, "b": {TG: 55}}, ChoiceFast)); got != "a,b" {
		t.Errorf("barely faster unloaded: %s", got)
	}
	// Ties: the normal order, this computer before others, members before workers.
	tie := []Host{
		{Computer: Computer{ID: "w", Name: "a-worker", Worker: true}},
		{Computer: Computer{ID: "m", Name: "m"}},
		{Computer: Computer{ID: "s", Name: "z", Self: true}},
	}
	if got := ids(rankHosts(tie, map[string]ModelFacts{"w": {TG: 10}, "m": {TG: 10}, "s": {TG: 10}}, ChoiceFast)); got != "s,m,w" {
		t.Errorf("tie: %s", got)
	}
}

// ---- routing in a mesh ------------------------------------------------------------

// choiceEnv is a mesh of this computer (d), a member (m) and a worker (v), all
// serving Qwen-9B, with prices to choose by.
func choiceEnv(t *testing.T) (*env, *meshFake, *bool) {
	e, mf := prefixEnv(t)
	on := true
	e.gw.d.CostsOn = func(context.Context) bool { return on }
	return e, mf, &on
}

func (e *env) facts(f map[string]ModelFacts) {
	e.gw.d.Facts = func(context.Context, string) map[string]ModelFacts { return f }
}

func ask(e *env, mf *meshFake, key, model string) (code int, to, body string) {
	res, b := e.do("POST", "/v1/chat/completions", key, fmt.Sprintf(`{"model":%q,"messages":[]}`, model))
	to = res.Header.Get("X-Forwarded-To") // set by the fake mesh; none = served here
	if to == "" {
		to = "self"
	}
	return res.StatusCode, to, b
}

func TestCheapPicksTheCheaperComputerEvenIfNotLoaded(t *testing.T) {
	e, mf, _ := choiceEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	// d (here) has it loaded; the mac doesn't, but is cheaper.
	mf.selfLoaded = true
	e.facts(map[string]ModelFacts{
		"nSelf": {OutPerMillion: f64(4), InPerMillion: f64(1)},
		"nMac":  {OutPerMillion: f64(1), InPerMillion: f64(1)},
		"nVps":  {OutPerMillion: f64(3)},
	})
	if code, to, _ := ask(e, mf, all, "Qwen-9B"); code != 200 || to != "self" {
		t.Fatalf("plain name should go to the loaded one: %d %s", code, to)
	}
	code, to, _ := ask(e, mf, all, "Qwen-9B:cheap")
	if code != 200 || to != "nMac" {
		t.Fatalf(":cheap went to %s (%d), want the cheaper, unloaded mac", to, code)
	}
	// The computer was sent the plain name.
	if c, _ := mf.last(); !strings.Contains(c.body, `"model":"Qwen-9B"`) || strings.Contains(c.body, "cheap") {
		t.Fatalf("the mac was sent %s", c.body)
	}
	// Anthropic protocol too.
	if res, _ := e.do("POST", "/anthropic/v1/messages", all, `{"model":"Qwen-9B:cheap","max_tokens":1,"messages":[]}`); res.StatusCode != 200 || res.Header.Get("X-Forwarded-To") != "nMac" {
		t.Fatalf("anthropic :cheap: %d to %s", res.StatusCode, res.Header.Get("X-Forwarded-To"))
	}
	// Free here beats everything, and is served by this computer, with the plain name.
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(0)}, "nMac": {OutPerMillion: f64(1)}})
	if code, to, _ := ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "self" {
		t.Fatalf("free here: %d %s", code, to)
	}
	if b := readBody(t, e.upstream()); !strings.Contains(b, `"model":"Qwen-9B"`) {
		t.Fatalf("the engine was sent %s", b)
	}
	// No prices or estimates anywhere: the normal order (loaded first).
	e.facts(nil)
	if code, to, _ := ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "self" {
		t.Fatalf("nothing known: %d %s", code, to)
	}
	mf.selfLoaded = false
	mf.peers[0].Loaded = true
	if code, to, _ := ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "nMac" {
		t.Fatalf("nothing known, mac loaded: %d %s", code, to)
	}
}

func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	b := new(strings.Builder)
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}

func TestFastWeighsHowBusyAComputerIs(t *testing.T) {
	e, mf, _ := choiceEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	mf.selfLoaded, mf.peers[0].Loaded, mf.peers[2].Loaded = true, true, true
	e.facts(map[string]ModelFacts{"nSelf": {TG: 40}, "nMac": {TG: 90}, "nVps": {TG: 60}})
	if _, to, _ := ask(e, mf, all, "Qwen-9B:fast"); to != "nMac" {
		t.Fatalf("fastest: %s", to)
	}
	mf.peers[0].Busy = 3 // mac: 90/4 = 22.5; vps 60 wins
	if _, to, _ := ask(e, mf, all, "Qwen-9B:fast"); to != "nVps" {
		t.Fatalf("busy mac: %s", to)
	}
	mf.peers[2].Busy = 1 // vps 30; here 40
	if _, to, _ := ask(e, mf, all, "Qwen-9B:fast"); to != "self" {
		t.Fatalf("busy vps: %s", to)
	}
	// Not loaded anywhere but the slow one: an unloaded fast one still wins when much faster.
	mf.selfLoaded, mf.peers[0].Loaded, mf.peers[2].Loaded = true, false, false
	mf.peers[0].Busy, mf.peers[2].Busy = 0, 0
	e.facts(map[string]ModelFacts{"nSelf": {TG: 40}, "nMac": {TG: 90}})
	if _, to, _ := ask(e, mf, all, "Qwen-9B:fast"); to != "nMac" {
		t.Fatalf("unloaded but much faster: %s", to)
	}
}

func TestChoiceNeedsTheCostsFeature(t *testing.T) {
	e, mf, on := choiceEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(9)}, "nMac": {OutPerMillion: f64(1)}})
	mf.selfLoaded = true
	*on = false
	// Off: the suffix is dropped and the normal routing serves it (loaded here), with the plain name.
	code, to, _ := ask(e, mf, all, "Qwen-9B:cheap")
	if code != 200 || to != "self" {
		t.Fatalf("costs off: %d %s", code, to)
	}
	if b := readBody(t, e.upstream()); !strings.Contains(b, `"model":"Qwen-9B"`) {
		t.Fatalf("the engine was sent %s", b)
	}
	if code, to, _ = ask(e, mf, all, "Qwen-9B:fast"); code != 200 || to != "self" {
		t.Fatalf("costs off, fast: %d %s", code, to)
	}
	// Without the hooks at all, the same.
	e.gw.d.CostsOn = nil
	if code, to, _ = ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "self" {
		t.Fatalf("no hook: %d %s", code, to)
	}
	// A name nobody has is still not found, with the suffix or without.
	*on = true
	e.gw.d.CostsOn = func(context.Context) bool { return *on }
	if code, _, _ = ask(e, mf, all, "Nothing:cheap"); code != 404 {
		t.Fatalf("unknown model: %d", code)
	}
}

func TestChoiceSuffixOnlyOnPlainNames(t *testing.T) {
	e, mf, _ := choiceEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(9)}, "nMac": {OutPerMillion: f64(1)}})
	mf.selfLoaded = true
	// With a prefix, the suffix is part of the model name: nobody has that model.
	for _, name := range []string{"d:Qwen-9B:cheap", "m:Qwen-9B:fast"} {
		if code, _, _ := ask(e, mf, all, name); code != 404 {
			t.Errorf("%s: %d, want 404", name, code)
		}
	}
	// A model really called "x:cheap" is used as named.
	e.setLocalModels(route("Qwen-9B"), route("tiny:cheap"))
	if code, to, _ := ask(e, mf, all, "tiny:cheap"); code != 200 || to != "self" {
		t.Errorf("a model named tiny:cheap: %d %s", code, to)
	}
}

func TestChoicePermissionsComeFirst(t *testing.T) {
	e, mf, _ := choiceEnv(t)
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(9)}, "nMac": {OutPerMillion: f64(1)}, "nVps": {OutPerMillion: f64(0.1)}})
	// The cheapest is the worker and the next the mac, but this key may use only this computer.
	here := e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{"desktop"}})
	if code, to, _ := ask(e, mf, here, "Qwen-9B:cheap"); code != 200 || to != "self" {
		t.Fatalf("only desktop allowed: %d %s", code, to)
	}
	macOnly := e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{"mac"}})
	if code, to, _ := ask(e, mf, macOnly, "Qwen-9B:cheap"); code != 200 || to != "nMac" {
		t.Fatalf("only mac allowed: %d %s", code, to)
	}
	// Nobody allowed has it: the same not-found as a model that doesn't exist.
	vpsOnly := e.key(auth.Grants{Models: []string{"Gemma"}, Nodes: []string{"vps"}})
	before := len(mf.calls)
	code, _, a := ask(e, mf, vpsOnly, "Gemma:cheap")
	_, _, b := ask(e, mf, vpsOnly, "Nope:cheap")
	if code != 404 || len(mf.calls) != before || strings.ReplaceAll(a, "Gemma", "X") != strings.ReplaceAll(b, "Nope", "X") {
		t.Fatalf("%d %s | %s (calls %d)", code, a, b, len(mf.calls)-before)
	}
	// A pattern for one computer's model only.
	pat := e.key(auth.Grants{Models: []string{"m:Qwen*"}})
	if code, to, _ := ask(e, mf, pat, "Qwen-9B:cheap"); code != 200 || to != "nMac" {
		t.Fatalf("pattern for the mac: %d %s", code, to)
	}
}

// A worker is a candidate for :cheap and :fast (the caller asked for the
// cheapest or the fastest), but a plain name still only reaches a worker when
// no member has the model.
func TestChoiceMayUseWorkersPlainNamesMayNot(t *testing.T) {
	e, mf, _ := choiceEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(9), TG: 10}, "nMac": {OutPerMillion: f64(5), TG: 20}, "nVps": {OutPerMillion: f64(1), TG: 100}})
	if code, to, _ := ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "nVps" {
		t.Fatalf("cheap should reach the worker: %d %s", code, to)
	}
	mf.selfLoaded, mf.peers[0].Loaded, mf.peers[2].Loaded = true, true, true
	if code, to, _ := ask(e, mf, all, "Qwen-9B:fast"); code != 200 || to != "nVps" {
		t.Fatalf("fast should reach the worker: %d %s", code, to)
	}
	for range 3 {
		if code, to, _ := ask(e, mf, all, "Qwen-9B"); code != 200 || to == "nVps" {
			t.Fatalf("a plain name went to the worker: %d %s", code, to)
		}
	}
	// Only the worker has it: a plain name may use it.
	if code, to, _ := ask(e, mf, all, "Vps-Only"); code != 200 || to != "nVps" {
		t.Fatalf("worker-only plain: %d %s", code, to)
	}
	if code, to, _ := ask(e, mf, all, "Vps-Only:cheap"); code != 200 || to != "nVps" {
		t.Fatalf("worker-only cheap: %d %s", code, to)
	}
}

func TestChoiceFailsOverToTheNextBest(t *testing.T) {
	e, mf, _ := choiceEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(9)}, "nMac": {OutPerMillion: f64(5)}, "nVps": {OutPerMillion: f64(1)}})
	// The cheapest (the worker) can't be reached: the mac is next.
	mf.peers[2].Fails = true
	code, to, body := ask(e, mf, all, "Qwen-9B:cheap")
	if code != 200 || to != "nMac" || body != "remote" {
		t.Fatalf("worker down: %d %s %q", code, to, body)
	}
	if len(mf.calls) < 2 || mf.calls[len(mf.calls)-2].node != "nVps" {
		t.Fatalf("the cheapest wasn't tried first: %+v", mf.calls)
	}
	// And the mac too: this computer serves it.
	mf.peers[0].Fails = true
	if code, to, _ = ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "self" {
		t.Fatalf("both down: %d %s", code, to)
	}
	// Nobody can: the last error is what the caller sees.
	e.rt.fail = errors.New("boom")
	if code, _, _ = ask(e, mf, all, "Qwen-9B:cheap"); code < 500 {
		t.Fatalf("all down: %d", code)
	}
	e.rt.fail = nil
	// This computer can't load it: the next one serves.
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(0)}, "nMac": {OutPerMillion: f64(5)}, "nVps": {OutPerMillion: f64(1)}})
	mf.peers[0].Fails, mf.peers[2].Fails = false, false
	e.rt.fail = errors.New("won't fit")
	if code, to, _ = ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "nVps" {
		t.Fatalf("local load failed: %d %s", code, to)
	}
	e.rt.fail = nil
	// An offline computer is never a candidate.
	mf.peers[2].Online = false
	e.facts(map[string]ModelFacts{"nSelf": {OutPerMillion: f64(9)}, "nMac": {OutPerMillion: f64(5)}, "nVps": {OutPerMillion: f64(1)}})
	if code, to, _ = ask(e, mf, all, "Qwen-9B:cheap"); code != 200 || to != "nMac" {
		t.Fatalf("offline: %d %s", code, to)
	}
}

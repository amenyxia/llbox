package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
)

func TestDirectoryParse(t *testing.T) {
	d := Directory{
		Self: Computer{ID: "nS", Name: "desktop", Prefix: "d", Self: true},
		Peers: []DirPeer{
			{Computer: Computer{ID: "nM", Name: "mac", Prefix: "m"}, Online: true},
			{Computer: Computer{ID: "nQ", Name: "q", Prefix: "qwen3"}},
			{Computer: Computer{ID: "nN", Name: "noprefix"}},
		},
	}
	for _, tc := range []struct {
		in        string
		computer  string // "" = plain
		wantModel string
	}{
		{"qwen-9b", "", "qwen-9b"},
		{"d:qwen-9b", "desktop", "qwen-9b"},
		{"m:qwen-9b", "mac", "qwen-9b"},
		{"d:qwen3:8b", "desktop", "qwen3:8b"}, // only the first colon counts
		{"qwen3:8b", "q", "8b"},               // here "qwen3" is a computer: it wins
		{"llama3:8b", "", "llama3:8b"},        // an Ollama tag: llama3 isn't a prefix
		{"x:model", "", "x:model"},            // unknown prefix: a plain name
		{"D:model", "", "D:model"},            // prefixes are lower case
		{":model", "", ":model"},              // nothing before the colon
		{"d:", "", "d:"},                      // nothing after it
		{"", "", ""},
		{"model:", "", "model:"},
	} {
		tg, plain := d.Parse(tc.in)
		got := ""
		if tg != nil {
			got = tg.Name
		}
		if got != tc.computer || plain != tc.wantModel {
			t.Errorf("Parse(%q) = %q, %q; want %q, %q", tc.in, got, plain, tc.computer, tc.wantModel)
		}
	}
	// An unlinked computer has no prefix and parses nothing.
	if tg, plain := (Directory{}).Parse("d:model"); tg != nil || plain != "d:model" {
		t.Errorf("unlinked: %v %q", tg, plain)
	}
}

// ---- a mesh to route in ----------------------------------------------------

type fakePeer struct {
	Computer
	Online bool
	Models []ModelRoute
	Loaded bool // it has its models loaded
	Busy   int  // requests in flight to them
	Fails  bool // forwarding to it fails (502)
}

// meshFake is a mesh with real picking rules: only computers allow accepts,
// members before workers, and nothing for peers that are offline.
type meshFake struct {
	mu    sync.Mutex
	self  Computer
	peers []fakePeer
	calls []fwdCall

	selfLoaded bool // this computer has its models loaded
	selfBusy   int
}

// Hosts makes meshFake a Chooser.
func (m *meshFake) Hosts(_ context.Context, model, proto string, local bool, allow func(Computer) bool) []Host {
	var out []Host
	if local {
		out = append(out, Host{Computer: m.self, Loaded: m.selfLoaded, Busy: m.selfBusy})
	}
	for _, p := range m.peers {
		if !p.Online || !allow(p.Computer) {
			continue
		}
		for _, r := range p.Models {
			if r.Model == model && r.speaks(proto) {
				out = append(out, Host{Computer: p.Computer, Loaded: p.Loaded, Busy: p.Busy})
				break
			}
		}
	}
	return out
}

func (m *meshFake) Directory(context.Context) Directory {
	d := Directory{Self: m.self}
	for _, p := range m.peers {
		d.Peers = append(d.Peers, DirPeer{Computer: p.Computer, Online: p.Online})
	}
	return d
}

func (m *meshFake) hosts(model, proto string, allow func(Computer) bool) (members, workers []string) {
	for _, p := range m.peers {
		if !p.Online || !allow(p.Computer) {
			continue
		}
		for _, r := range p.Models {
			if r.Model == model && r.speaks(proto) {
				if p.Worker {
					workers = append(workers, p.ID)
				} else {
					members = append(members, p.ID)
				}
			}
		}
	}
	return
}

func (m *meshFake) PickModel(_ context.Context, model, proto string, local bool, allow func(Computer) bool) string {
	members, workers := m.hosts(model, proto, allow)
	if len(members) == 0 && !local {
		members = workers
	}
	if len(members) == 0 || local {
		return ""
	}
	return members[0]
}

func (m *meshFake) HasModel(_ context.Context, node, model, proto string) bool {
	for _, p := range m.peers {
		if p.ID == node && p.Online {
			for _, r := range p.Models {
				if r.Model == model && r.speaks(proto) {
					return true
				}
			}
		}
	}
	return false
}

func (m *meshFake) PickMount(context.Context, string, bool, func(Computer) bool) string { return "" }

func (m *meshFake) Models(context.Context) []HostedModel {
	var out []HostedModel
	for _, p := range m.peers {
		if p.Online {
			for _, r := range p.Models {
				out = append(out, HostedModel{Computer: p.Computer, Route: r})
			}
		}
	}
	return out
}

func (m *meshFake) Forward(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal) {
	m.mu.Lock()
	m.calls = append(m.calls, fwdCall{node, path, string(body), p})
	m.mu.Unlock()
	for _, p := range m.peers {
		if p.ID == node && p.Fails {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte(`{"error":{"code":"node_unavailable"}}`))
			return
		}
	}
	w.Header().Set("X-Forwarded-To", node)
	w.Write([]byte("remote"))
}

func (m *meshFake) last() (fwdCall, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.calls) == 0 {
		return fwdCall{}, false
	}
	return m.calls[len(m.calls)-1], true
}

func route(model string, protos ...string) ModelRoute {
	if len(protos) == 0 {
		protos = []string{"openai", "anthropic"}
	}
	return ModelRoute{Model: model, Protocols: protos}
}

// drain keeps the fake upstream's request channel from filling up.
func (e *env) drainSeen(t *testing.T) {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-e.seen:
			case <-done:
				return
			}
		}
	}()
}

func (e *env) setLocalModels(models ...ModelRoute) {
	port := e.rt.ports["Qwen-9B"]
	for _, m := range models {
		e.rt.ports[m.Model] = port
	}
	e.gw.routes.source = func(context.Context) (Table, error) { return Table{Models: models}, nil }
	e.gw.Invalidate()
}

func prefixEnv(t *testing.T) (*env, *meshFake) {
	e := newEnv(t)
	mf := &meshFake{
		self: Computer{ID: "nSelf", Name: "desktop", Prefix: "d", Self: true},
		peers: []fakePeer{
			{Computer: Computer{ID: "nMac", Name: "mac", Prefix: "m"}, Online: true, Models: []ModelRoute{route("Qwen-9B"), route("Mac-Only")}},
			{Computer: Computer{ID: "nOff", Name: "off", Prefix: "o"}, Online: false, Models: []ModelRoute{route("Qwen-9B")}},
			{Computer: Computer{ID: "nVps", Name: "vps", Prefix: "v", Worker: true}, Online: true, Models: []ModelRoute{route("Qwen-9B"), route("Vps-Only")}},
		},
	}
	e.gw.d.Remote = mf
	e.gw.d.Self = func() []string { return []string{"desktop", "nSelf"} }
	e.setLocalModels(route("Qwen-9B"), route("Gemma", "openai"))
	return e, mf
}

func TestPrefixedRequests(t *testing.T) {
	e, mf := prefixEnv(t)
	all := e.key(auth.Grants{Models: []string{"*"}})
	noChoice := false
	plainOnly := e.key(auth.Grants{Models: []string{"*"}, ChooseComputer: &noChoice})
	onlyMac := e.key(auth.Grants{Models: []string{"m:*"}})
	chat := func(model string) string { return fmt.Sprintf(`{"model":%q,"messages":[]}`, model) }

	type result struct {
		code int
		node string // forwarded to
		body string // what the other computer was sent
	}
	do := func(key, model string) result {
		before := len(mf.calls)
		res, body := e.do("POST", "/v1/chat/completions", key, chat(model))
		r := result{code: res.StatusCode}
		if len(mf.calls) > before {
			c, _ := mf.last()
			r.node, r.body = c.node, c.body
		}
		_ = body
		return r
	}

	// A prefix picks the computer, whatever else could serve the model.
	if r := do(all, "m:Qwen-9B"); r.code != 200 || r.node != "nMac" || !strings.Contains(r.body, `"model":"Qwen-9B"`) {
		t.Errorf("m:Qwen-9B: %+v (the other computer must be sent the plain name)", r)
	}
	if r := do(all, "v:Qwen-9B"); r.code != 200 || r.node != "nVps" {
		t.Errorf("v:Qwen-9B: %+v", r)
	}
	// The local computer's own prefix serves here, with the plain name.
	if r := do(all, "d:Gemma"); r.code != 200 || r.node != "" {
		t.Errorf("d:Gemma: %+v", r)
	}
	up := e.upstream()
	if b, _ := io.ReadAll(up.Body); !strings.Contains(string(b), `"model":"Gemma"`) {
		t.Errorf("the engine was sent %s, want the plain model name", b)
	}
	// No fallback: that computer doesn't have it, even though others do.
	if r := do(all, "m:Gemma"); r.code != 404 || r.node != "" {
		t.Errorf("m:Gemma: %+v", r)
	}
	if r := do(all, "d:Mac-Only"); r.code != 404 || r.node != "" {
		t.Errorf("d:Mac-Only: %+v", r)
	}
	// Offline: a plain, protocol-shaped error naming the computer.
	res, body := e.do("POST", "/v1/chat/completions", all, chat("o:Qwen-9B"))
	if res.StatusCode != 503 || !strings.Contains(body, "off is offline") || !strings.Contains(body, `"error"`) {
		t.Errorf("o:Qwen-9B: %d %s", res.StatusCode, body)
	}
	res, body = e.do("POST", "/anthropic/v1/messages", all, `{"model":"o:Qwen-9B","max_tokens":1,"messages":[]}`)
	if res.StatusCode != 503 || !strings.Contains(body, "off is offline") || !strings.Contains(body, `"type":"error"`) {
		t.Errorf("anthropic offline: %d %s", res.StatusCode, body)
	}
	// An unknown prefix is just a name nobody has.
	if r := do(all, "x:Qwen-9B"); r.code != 404 {
		t.Errorf("x:Qwen-9B: %+v", r)
	}

	// choose_computer: false refuses prefixed names like unknown models, and
	// still serves plain ones.
	if r := do(plainOnly, "m:Qwen-9B"); r.code != 404 || r.node != "" {
		t.Errorf("prefixed with choose_computer off: %+v", r)
	}
	if r := do(plainOnly, "d:Gemma"); r.code != 404 {
		t.Errorf("own prefix with choose_computer off: %+v", r)
	}
	if r := do(plainOnly, "Gemma"); r.code != 200 {
		t.Errorf("plain with choose_computer off: %+v", r)
	}
	// A pattern tied to a computer allows the model only there.
	if r := do(onlyMac, "m:Qwen-9B"); r.code != 200 || r.node != "nMac" {
		t.Errorf("m:Qwen-9B with m:*: %+v", r)
	}
	if r := do(onlyMac, "v:Qwen-9B"); r.code != 404 {
		t.Errorf("v:Qwen-9B with m:*: %+v", r)
	}
	if r := do(onlyMac, "Qwen-9B"); r.code != 200 || r.node != "nMac" {
		t.Errorf("plain Qwen-9B with m:* must go to the mac, not here or the worker: %+v", r)
	}
	if r := do(onlyMac, "Gemma"); r.code != 404 {
		t.Errorf("plain Gemma with m:*: %+v", r)
	}
}

// A computer a key may not use is never a candidate, not even as the
// fallback, and answering about the rest says nothing about it.
func TestRoutingNeverTouchesDisallowedComputers(t *testing.T) {
	e, mf := prefixEnv(t)
	chat := `{"model":"Qwen-9B","messages":[]}`
	// May only use the mac (by node) although this computer and the worker have it too.
	k := e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{"mac"}})
	for range 5 {
		res, _ := e.do("POST", "/v1/chat/completions", k, chat)
		c, _ := mf.last()
		if res.StatusCode != 200 || c.node != "nMac" {
			t.Fatalf("went to %q (%d)", c.node, res.StatusCode)
		}
	}
	// Not the mac, and the model is only on the mac.
	k = e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{"vps"}})
	before := len(mf.calls)
	if res, _ := e.do("POST", "/v1/chat/completions", k, `{"model":"Mac-Only"}`); res.StatusCode != 404 {
		t.Fatalf("Mac-Only for a key limited to vps: %d", res.StatusCode)
	}
	if res, _ := e.do("POST", "/v1/chat/completions", k, `{"model":"Gemma"}`); res.StatusCode != 404 {
		t.Fatalf("Gemma (only here) for a key limited to vps: %d", res.StatusCode)
	}
	if len(mf.calls) != before {
		t.Fatal("a request was forwarded to a computer the key may not use")
	}
	// The same answer for a model that exists and one that doesn't.
	_, a := e.do("POST", "/v1/chat/completions", k, `{"model":"Mac-Only"}`)
	_, b := e.do("POST", "/v1/chat/completions", k, `{"model":"Mac-Only2"}`)
	if strings.ReplaceAll(a, "Mac-Only", "X") != strings.ReplaceAll(b, "Mac-Only2", "X") {
		t.Fatalf("answers differ:\n%s\n%s", a, b)
	}
	// A pattern naming a computer is not a way onto a computer the key may not use.
	k = e.key(auth.Grants{Models: []string{"m:*"}, Nodes: []string{"vps"}})
	if res, _ := e.do("POST", "/v1/chat/completions", k, `{"model":"m:Qwen-9B"}`); res.StatusCode != 404 {
		t.Fatalf("m:Qwen-9B for a vps-only key: %d", res.StatusCode)
	}
	// Workers are used for plain names only when no allowed member has the model.
	k = e.key(auth.Grants{Models: []string{"Vps-Only", "Qwen-9B"}, Nodes: []string{"vps"}})
	e.do("POST", "/v1/chat/completions", k, chat)
	if c, _ := mf.last(); c.node != "nVps" {
		t.Fatalf("with only the worker allowed, went to %q", c.node)
	}
}

// ---- listing == usable --------------------------------------------------------

// What a listing says and what the gateway accepts must be the same set.
func TestListingMatchesWhatIsUsable(t *testing.T) {
	protos := [][]string{{"openai"}, {"anthropic"}, {"openai", "anthropic"}}
	modelPool := []string{"qwen3:8b", "qwen3-14b", "llama3:8b", "gemma", "b:odd", "d:x", "mixtral"}
	prefixPool := []string{"a", "b", "c", "d", "qwen3", ""}
	patternPool := []string{"*", "qwen*", "qwen3:*", "re:^qwen3-.*$", "re:^(llama3:8b|gemma)$", "b:*", "c:gemma", "re:b:qwen.*",
		"qwen3:8b", "d:*", "a:mixtral", "re:.*:.*", "nothing", "b:odd", "*:*"}
	nodePool := []string{"self", "n1", "n2", "n3", "w1", "elsewhere"}

	for seed := int64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewSource(seed))
		pick := func(pool []string, n int) []string {
			var out []string
			for _, i := range rng.Perm(len(pool))[:n] {
				out = append(out, pool[i])
			}
			return out
		}
		e := newEnv(t)
		e.drainSeen(t)
		// Computers: this one and four peers, with random prefixes (kept
		// unique like the mesh does), models, protocols and state.
		used := map[string]bool{}
		prefix := func() string {
			p := prefixPool[rng.Intn(len(prefixPool))]
			if p == "" || used[p] {
				return ""
			}
			used[p] = true
			return p
		}
		linked := rng.Intn(5) > 0
		self := Computer{ID: "nSelf", Name: "self", Self: true}
		if linked {
			self.Prefix = prefix()
		}
		mf := &meshFake{self: self}
		models := func() []ModelRoute {
			var out []ModelRoute
			for _, m := range pick(modelPool, rng.Intn(4)) {
				out = append(out, route(m, protos[rng.Intn(len(protos))]...))
			}
			return out
		}
		if linked {
			for i, name := range []string{"n1", "n2", "n3", "w1"} {
				mf.peers = append(mf.peers, fakePeer{
					Computer: Computer{ID: "id-" + name, Name: name, Prefix: prefix(), Worker: i == 3},
					Online:   rng.Intn(4) > 0, Models: models(),
				})
			}
		}
		e.gw.d.Remote, e.gw.d.Self = mf, func() []string { return []string{"self", "nSelf"} }
		costsOn := rng.Intn(2) == 0
		e.gw.d.CostsOn = func(context.Context) bool { return costsOn }
		e.setLocalModels(models()...)

		// The names someone could ask for.
		var asked []string
		asked = append(asked, "nothing", "x:gemma", ":gemma", "gemma:")
		for _, m := range modelPool {
			asked = append(asked, m, m+":cheap", m+":fast")
			for _, p := range prefixPool[:5] {
				asked = append(asked, p+":"+m, p+":"+m+":cheap")
			}
		}

		for k := 0; k < 12; k++ {
			g := auth.Grants{Models: pick(patternPool, rng.Intn(5))}
			if rng.Intn(3) == 0 {
				g.Nodes = pick(nodePool, 1+rng.Intn(3))
			}
			if rng.Intn(3) == 0 {
				g.Protocols = pick([]string{"openai", "anthropic"}, 1+rng.Intn(2))
			}
			if rng.Intn(3) == 0 {
				no := false
				g.ChooseComputer = &no
			}
			key := e.key(g)
			desc := fmt.Sprintf("seed %d, grants %+v (choose %v)", seed, g, g.CanChooseComputer())
			for _, pr := range []struct{ proto, list, post, body string }{
				{"openai", "/v1/models", "/v1/chat/completions", `{"model":%q}`},
				{"anthropic", "/anthropic/v1/models", "/anthropic/v1/messages", `{"model":%q,"max_tokens":1}`},
			} {
				_, listBody := e.do("GET", pr.list, key, "")
				var lr struct {
					Data []struct{ ID string }
				}
				if err := json.Unmarshal([]byte(listBody), &lr); err != nil {
					t.Fatalf("%s: %v %s", desc, err, listBody)
				}
				listed := map[string]bool{}
				for _, m := range lr.Data {
					if listed[m.ID] {
						t.Fatalf("%s: %q listed twice", desc, m.ID)
					}
					listed[m.ID] = true
				}
				accepted := map[string]string{}
				offline := map[string]bool{}
				try := func(name string) {
					if _, done := accepted[name]; done || offline[name] {
						return
					}
					res, body := e.do("POST", pr.post, key, fmt.Sprintf(pr.body, name))
					switch {
					case res.StatusCode == 404:
					case res.StatusCode == 503 && strings.Contains(body, "is offline"):
						offline[name] = true
					case res.StatusCode >= 500 && res.StatusCode != 502:
						t.Fatalf("%s: %s %q: %d %s", desc, pr.proto, name, res.StatusCode, body)
					default:
						accepted[name] = body
					}
				}
				for _, a := range asked {
					try(a)
				}
				for name := range listed { // names the list has that nobody thought to ask
					try(name)
				}
				for name := range listed {
					if _, ok := accepted[name]; !ok {
						t.Errorf("%s: %s lists %q but the gateway doesn't accept it", desc, pr.proto, name)
					}
				}
				for name := range accepted {
					// ":cheap" and ":fast" are accepted but never listed; they
					// mean the plain name, which must then be listed.
					if plain, choice := SplitChoice(name); choice != "" {
						if listed[name] {
							t.Errorf("%s: %s lists %q, a name with a routing suffix", desc, pr.proto, name)
						}
						if _, ok := accepted[plain]; !ok {
							t.Errorf("%s: %s accepts %q but not %q", desc, pr.proto, name, plain)
						}
						continue
					}
					if !listed[name] {
						t.Errorf("%s: %s accepts %q but doesn't list it (list: %v)", desc, pr.proto, name, sortedKeys(listed))
					}
				}
				for name := range offline { // an offline computer's models are neither listed nor served
					if listed[name] {
						t.Errorf("%s: %s lists %q of an offline computer", desc, pr.proto, name)
					}
				}
			}
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The key editor's preview is the listing.
func TestPreviewModelsIsTheListing(t *testing.T) {
	e, _ := prefixEnv(t)
	g := auth.Grants{Models: []string{"Qwen*", "m:Mac-Only"}}
	key := e.key(g)
	_, body := e.do("GET", "/v1/models", key, "")
	var lr struct{ Data []struct{ ID string } }
	json.Unmarshal([]byte(body), &lr)
	want := map[string]bool{}
	for _, m := range lr.Data {
		want[m.ID] = true
	}
	got := e.gw.PreviewModels(context.Background(), g)
	if len(got) != len(want) {
		t.Fatalf("preview %v, listing %v", got, sortedKeys(want))
	}
	for _, m := range got {
		if !want[m] {
			t.Fatalf("preview has %q, listing doesn't: %v", m, sortedKeys(want))
		}
	}
	// "m:Mac-Only" lets the key use that model on the mac, so the plain name
	// works too (it can only go to the mac).
	for _, must := range []string{"Qwen-9B", "Mac-Only", "d:Qwen-9B", "m:Qwen-9B", "v:Qwen-9B", "m:Mac-Only"} {
		if !want[must] {
			t.Errorf("%q missing from %v", must, sortedKeys(want))
		}
	}
	for _, mustNot := range []string{"Gemma", "o:Qwen-9B", "d:Gemma", "d:Mac-Only", "v:Mac-Only"} {
		if want[mustNot] {
			t.Errorf("%q should not be listed: %v", mustNot, sortedKeys(want))
		}
	}
}

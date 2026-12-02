package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

type fwdCall struct {
	node, path, body string
	p                *auth.Principal
}

// fakeRemote is a scripted mesh: it answers picks from tables and records
// every Forward.
type fakeRemote struct {
	mu        sync.Mutex
	models    map[string]string // model -> node
	mounts    map[string]string // mount -> node
	listed    []ModelRoute
	dir       Directory
	picks     int
	forwarded []fwdCall
}

func (f *fakeRemote) Directory(context.Context) Directory { return f.dir }
func (f *fakeRemote) PickModel(_ context.Context, model, _ string, _ bool, allow func(Computer) bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.picks++
	if n := f.models[model]; n != "" && allow(Computer{ID: n, Name: n}) {
		return n
	}
	return ""
}
func (f *fakeRemote) HasModel(_ context.Context, node, model, _ string) bool {
	return f.models[model] == node
}
func (f *fakeRemote) PickMount(_ context.Context, name string, local bool, allow func(Computer) bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.picks++
	if local {
		return ""
	}
	if n := f.mounts[name]; n != "" && allow(Computer{ID: n, Name: n}) {
		return n
	}
	return ""
}
func (f *fakeRemote) Models(context.Context) []HostedModel {
	var out []HostedModel
	for _, r := range f.listed {
		out = append(out, HostedModel{Computer: Computer{ID: "nB", Name: "nB"}, Route: r})
	}
	return out
}
func (f *fakeRemote) Forward(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal) {
	f.mu.Lock()
	f.forwarded = append(f.forwarded, fwdCall{node, path, string(body), p})
	f.mu.Unlock()
	w.Header().Set("X-Forwarded-To", node)
	w.Write([]byte("remote"))
}
func (f *fakeRemote) calls() []fwdCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fwdCall(nil), f.forwarded...)
}

func withRemote(t *testing.T, f *fakeRemote) *env {
	e := newEnv(t)
	e.gw.d.Remote = f // before any request is served
	return e
}

// serveFwd runs ServeForwarded behind the same request-info middleware the
// gateway listener uses.
func serveFwd(e *env, p *auth.Principal, method, path, body string, hdr ...string) (*httptest.ResponseRecorder, string) {
	h := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.gw.ServeForwarded(w, r, p) }),
		httpx.WithRequestInfo(httpx.NewClientIP(nil), "gateway"))
	r := httptest.NewRequest(method, "http://node"+path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	b, _ := io.ReadAll(w.Result().Body)
	return w, string(b)
}

func (e *env) principal(g auth.Grants) *auth.Principal {
	e.t.Helper()
	_, k, err := e.auth.CreateKey(context.Background(), e.owner, auth.NewKey{Name: "fk", Grants: g})
	if err != nil {
		e.t.Fatal(err)
	}
	p, err := e.auth.PrincipalFor(context.Background(), "key:"+k.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestMeshModelRouting(t *testing.T) {
	const chat = `{"model":"Qwen-9B","messages":[]}`
	cases := []struct {
		name      string
		models    map[string]string
		grants    auth.Grants
		path      string
		body      string
		wantCode  int
		wantNode  string // "" = served locally
		wantPicks int
	}{
		{"remote has it loaded", map[string]string{"Qwen-9B": "nB"}, auth.Grants{Models: []string{"*"}}, "/v1/chat/completions", chat, 200, "nB", 1},
		{"stay local", nil, auth.Grants{Models: []string{"*"}}, "/v1/chat/completions", chat, 200, "", 1},
		{"anthropic path forwarded as-is", map[string]string{"Qwen-9B": "nB"}, auth.Grants{Models: []string{"*"}}, "/anthropic/v1/messages", `{"model":"Qwen-9B","max_tokens":1,"messages":[]}`, 200, "nB", 1},
		{"forbidden model is never forwarded", map[string]string{"Gemma": "nB"}, auth.Grants{Models: []string{"Qwen-*"}}, "/v1/chat/completions", `{"model":"Gemma"}`, 404, "", 1},
		{"remote-only model", map[string]string{"Remote-Only": "nC"}, auth.Grants{Models: []string{"*"}}, "/v1/chat/completions", `{"model":"Remote-Only"}`, 200, "nC", 1},
		{"unknown everywhere", nil, auth.Grants{Models: []string{"*"}}, "/v1/chat/completions", `{"model":"Nope"}`, 404, "", 1},
		{"protocol not granted is not forwarded", map[string]string{"Qwen-9B": "nB"}, auth.Grants{Models: []string{"*"}, Protocols: []string{"anthropic"}}, "/v1/chat/completions", chat, 404, "", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRemote{models: tc.models}
			e := withRemote(t, f)
			res, body := e.do("POST", tc.path, e.key(tc.grants), tc.body)
			if res.StatusCode != tc.wantCode {
				t.Fatalf("%d %s", res.StatusCode, body)
			}
			calls := f.calls()
			if tc.wantNode == "" {
				if len(calls) != 0 {
					t.Fatalf("forwarded: %+v", calls)
				}
			} else {
				if len(calls) != 1 || calls[0].node != tc.wantNode || calls[0].path != tc.path || calls[0].body != tc.body {
					t.Fatalf("forward: %+v", calls)
				}
				if p := calls[0].p; p == nil || p.Kind != "key" || p.KeyID == "" {
					t.Fatalf("forwarded as %+v", p)
				}
				if res.Header.Get("X-Forwarded-To") != tc.wantNode {
					t.Fatalf("response didn't come from the remote: %v", res.Header)
				}
				// The body must still be intact when it was read for inspection.
			}
			if f.picks != tc.wantPicks {
				t.Fatalf("picks = %d, want %d", f.picks, tc.wantPicks)
			}
		})
	}
}

func TestMeshForwardNeedsKey(t *testing.T) {
	f := &fakeRemote{models: map[string]string{"Qwen-9B": "nB"}}
	e := withRemote(t, f)
	for _, key := range []string{"", "llb_bad_key"} {
		if res, _ := e.do("POST", "/v1/chat/completions", key, `{"model":"Qwen-9B"}`); res.StatusCode != 401 {
			t.Errorf("key %q: %d", key, res.StatusCode)
		}
	}
	if len(f.calls()) != 0 || f.picks != 0 {
		t.Fatal("unauthenticated request reached the mesh")
	}
}

func TestServeForwardedNeverForwardsOn(t *testing.T) {
	// The fake would send everything elsewhere; a forwarded request must
	// still be served here (no loops).
	f := &fakeRemote{models: map[string]string{"Qwen-9B": "nB", "Nope": "nB"}, mounts: map[string]string{"comfyui": "nB", "ghost": "nB"}}
	e := withRemote(t, f)
	all := e.principal(auth.Grants{Models: []string{"*"}, Mounts: []string{"*"}})

	cases := []struct {
		name   string
		p      *auth.Principal
		method string
		path   string
		body   string
		want   int
		inBody string
	}{
		{"model", all, "POST", "/v1/chat/completions", `{"model":"Qwen-9B","messages":[]}`, 200, `"path":"/v1/chat/completions"`},
		{"anthropic", all, "POST", "/anthropic/v1/messages", `{"model":"Qwen-9B","max_tokens":1,"messages":[]}`, 200, `"path":"/v1/messages"`},
		{"unknown model here, known remotely", all, "POST", "/v1/chat/completions", `{"model":"Nope"}`, 404, "not_found_error"},
		{"model not granted", e.principal(auth.Grants{Models: []string{"Gemma"}}), "POST", "/v1/chat/completions", `{"model":"Qwen-9B"}`, 404, "not_found_error"},
		{"model list is local only", all, "GET", "/v1/models", "", 200, "Qwen-9B"},
		{"path mount", all, "GET", "/m/comfyui/some/page", "", 200, "app:/some/page"},
		{"subdomain mount keeps full path", all, "GET", "/s/comfyui/some/page", "", 200, "app:/some/page"},
		{"mount root", all, "GET", "/m/comfyui", "", 200, "app:/"},
		{"mount unknown here", all, "GET", "/m/ghost/x", "", 404, "no_route"},
		{"mount not granted", e.principal(auth.Grants{Mounts: []string{"other"}}), "GET", "/m/comfyui/x", "", 403, "forbidden"},
		{"account without mounts.use", &auth.Principal{Kind: "account", AccountID: "a", Username: "u", Caps: auth.NewCapSet(auth.ModelsRead)}, "GET", "/m/comfyui/x", "", 403, "forbidden"},
		{"account with mounts.use", &auth.Principal{Kind: "account", AccountID: "a", Username: "u", Caps: auth.NewCapSet(auth.MountsUse)}, "GET", "/m/comfyui/x", "", 200, "app:/x"},
		{"outside the forwarded namespace", all, "GET", "/health", "", 404, ""},
		{"api path", all, "GET", "/api/v2/system/info", "", 404, ""},
		{"bare /m/", all, "GET", "/m/", "", 404, ""},
		{"/v1 without trailing", all, "GET", "/v1", "", 404, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, body := serveFwd(e, tc.p, tc.method, tc.path, tc.body, "Content-Type", "application/json")
			if w.Code != tc.want || !strings.Contains(body, tc.inBody) {
				t.Fatalf("%d %s, want %d containing %q", w.Code, body, tc.want, tc.inBody)
			}
		})
	}
	if len(f.calls()) != 0 || f.picks != 0 {
		t.Fatalf("a forwarded request consulted the mesh: picks=%d calls=%v", f.picks, f.calls())
	}
	// Credentials in a forwarded request are ignored: the signed principal is
	// the identity, so a junk or foreign bearer changes nothing and reaches no one.
	w, body := serveFwd(e, all, "POST", "/v1/chat/completions", `{"model":"Qwen-9B"}`, "Authorization", "Bearer llb_garbage")
	if w.Code != 200 {
		t.Fatalf("bearer on a forwarded request changed the outcome: %d %s", w.Code, body)
	}
	for _, up := range drain(e) {
		if up.Header.Get("Authorization") != "" {
			t.Fatalf("bearer leaked upstream: %v", up.Header)
		}
	}
}

func drain(e *env) []*http.Request {
	var out []*http.Request
	for {
		select {
		case r := <-e.seen:
			out = append(out, r)
		default:
			return out
		}
	}
}

func TestMeshMountRouting(t *testing.T) {
	f := &fakeRemote{mounts: map[string]string{"remoteapp": "nB", "comfyui": "nB"}}
	e := withRemote(t, f)
	// "comfyui" is local: PickMount is told so and declines. "remoteapp"
	// exists only on nB.
	key := e.key(auth.Grants{Mounts: []string{"*"}})
	denied := e.key(auth.Grants{Mounts: []string{"other"}})

	res, body := e.do("GET", "/remoteapp/a/b?x=1", key, "")
	if res.StatusCode != 200 || body != "remote" {
		t.Fatalf("remote mount: %d %s", res.StatusCode, body)
	}
	calls := f.calls()
	if len(calls) != 1 || calls[0].node != "nB" || calls[0].path != "/m/remoteapp/a/b" || calls[0].p.Kind != "key" {
		t.Fatalf("forward: %+v", calls)
	}
	// Local mounts stay local.
	if res, body := e.do("GET", "/comfyui/x", key, ""); res.StatusCode != 200 || body != "app:/x" {
		t.Fatalf("local mount: %d %s", res.StatusCode, body)
	}
	e.upstream()
	// A key that can't use the mount is refused before anything is forwarded.
	n := len(f.calls())
	if res, _ := e.do("GET", "/remoteapp/a", denied, ""); res.StatusCode != 403 {
		t.Fatalf("denied: %d", res.StatusCode)
	}
	if res, _ := e.do("GET", "/remoteapp/a", "", ""); res.StatusCode != 401 {
		t.Fatalf("no key: %d", res.StatusCode)
	}
	if len(f.calls()) != n {
		t.Fatal("unauthorized request was forwarded")
	}
	// Unknown everywhere.
	if res, _ := e.do("GET", "/nothing/a", key, ""); res.StatusCode != 404 {
		t.Fatalf("unknown mount: %d", res.StatusCode)
	}
}

func TestMeshListModelsMerges(t *testing.T) {
	f := &fakeRemote{listed: []ModelRoute{
		{Model: "Remote-1", Protocols: []string{"openai"}},
		{Model: "Qwen-9B", Protocols: []string{"openai"}}, // also local: listed once
		{Model: "Forbidden", Protocols: []string{"openai"}},
		{Model: "AnthropicOnly", Protocols: []string{"anthropic"}},
	}}
	e := withRemote(t, f)
	key := e.key(auth.Grants{Models: []string{"Qwen-*", "Remote-*", "AnthropicOnly"}})
	_, body := e.do("GET", "/v1/models", key, "")
	if strings.Count(body, `"Qwen-9B"`) != 1 || !strings.Contains(body, "Remote-1") ||
		strings.Contains(body, "Forbidden") || strings.Contains(body, "AnthropicOnly") || strings.Contains(body, "Gemma") {
		t.Fatalf("list: %s", body)
	}
	// Concurrent listings must not race on the cached route table.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.do("GET", "/v1/models", key, "")
		}()
	}
	wg.Wait()
}

func TestMeshRespectsKeyNodeGrants(t *testing.T) {
	f := &fakeRemote{models: map[string]string{"Qwen-9B": "nB"}}
	e := withRemote(t, f)
	key := e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{"node-a"}})
	e.do("POST", "/v1/chat/completions", key, `{"model":"Qwen-9B"}`)
	for _, c := range f.calls() {
		if c.node == "nB" {
			t.Fatalf("key restricted to node-a was forwarded to %s", c.node)
		}
	}
}

// A key limited to other nodes can't use this one, even for local models,
// and isn't shown them; the node may be named by name or id.
func TestSelfNodeGrant(t *testing.T) {
	e := newEnv(t)
	e.gw.d.Self = func() []string { return []string{"here", "nHERE"} }
	other := e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{"elsewhere"}})
	if res, body := e.do("POST", "/v1/chat/completions", other, `{"model":"Qwen-9B","messages":[]}`); res.StatusCode != 404 {
		t.Fatalf("other-node key served locally: %d %s", res.StatusCode, body)
	}
	if _, body := e.do("GET", "/v1/models", other, ""); strings.Contains(body, "Qwen-9B") {
		t.Fatalf("other-node key lists local models: %s", body)
	}
	for _, n := range []string{"here", "nHERE", "h*"} {
		k := e.key(auth.Grants{Models: []string{"*"}, Nodes: []string{n}})
		if _, body := e.do("GET", "/v1/models", k, ""); !strings.Contains(body, "Qwen-9B") {
			t.Fatalf("nodes:[%s] can't see local models: %s", n, body)
		}
	}
}

func TestForwardMountPath(t *testing.T) {
	for _, tc := range []struct {
		name, rest, full string
		sub              bool
		want             string
	}{
		{"app", "/a/b", "/m/app/a/b", false, "/m/app/a/b"},
		{"app", "", "/m/app", false, "/m/app"},
		{"app", "", "/deep/page", true, "/s/app/deep/page"},
		{"app", "", "/", true, "/s/app/"},
	} {
		if got := ForwardMountPath(tc.name, tc.rest, tc.sub, tc.full); got != tc.want {
			t.Errorf("%+v = %q want %q", tc, got, tc.want)
		}
	}
}

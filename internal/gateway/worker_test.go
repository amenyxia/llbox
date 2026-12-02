package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/usage"
)

// workerRemote is a mesh whose node "nW" is a worker: it answers like a
// worker would (an OpenAI reply with token counts) and has no keys or counters.
type workerRemote struct {
	fakeRemote
	mu2     sync.Mutex
	reached int
}

func (f *workerRemote) Worker(node string) bool { return node == "nW" }
func (f *workerRemote) ForwardWith(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal, modify func(*http.Response) error) {
	f.mu2.Lock()
	f.reached++
	f.mu2.Unlock()
	res := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"Hi"}}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`))}
	if modify != nil {
		modify(res)
	}
	w.Header().Set("Content-Type", "application/json")
	io.Copy(w, res.Body) // reading to the end completes the tap
	res.Body.Close()
}

func keyID(t *testing.T, e *env, secret string) string {
	t.Helper()
	keys, _ := e.auth.ListKeys(context.Background(), "")
	for _, x := range keys {
		if strings.HasPrefix(secret, "llb_"+x.ID+"_") {
			return x.ID
		}
	}
	t.Fatal("key not found")
	return ""
}

// A worker has no keys, so the member the client entered at enforces the
// key's limits and counts the usage of what the worker served.
func TestModelOnWorkerIsLimitedAndCountedByTheMember(t *testing.T) {
	f := &workerRemote{fakeRemote: fakeRemote{models: map[string]string{"Remote-Only": "nW"}}}
	e := newEnv(t)
	e.gw.d.Remote = f
	k := e.key(auth.Grants{Models: []string{"*"}})
	id := keyID(t, e, k)
	if err := e.meter.SetLimits(context.Background(), id, usage.Limits{RPM: 2}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Remote-Only"}`); res.StatusCode != 200 || !strings.Contains(body, "Hi") {
			t.Fatalf("request %d: %d %s", i, res.StatusCode, body)
		}
	}
	res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Remote-Only"}`)
	if res.StatusCode != 429 || !strings.Contains(body, "rate_limit") {
		t.Fatalf("third request: %d %s", res.StatusCode, body)
	}
	if f.reached != 2 {
		t.Fatalf("the worker saw %d requests, want 2 (the third was limited on the member)", f.reached)
	}
	tot, err := e.meter.Totals(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	in, out := tot["day"][usage.UnitTokensIn], tot["day"][usage.UnitTokensOut]
	if in != 10 || out != 6 || tot["day"][usage.UnitRequests] != 2 {
		t.Fatalf("member counted %v in / %v out tokens, want 10 / 6 (%v)", in, out, tot)
	}
}

// Limits are the member's: a worker's own gateway code skips them for the
// requests members forward, and writes no usage (it has no keys).
func TestWorkerSkipsKeyLimitsForMemberRequests(t *testing.T) {
	e := newEnv(t)
	e.gw.d.Worker = func() bool { return true }
	p := e.principal(auth.Grants{Models: []string{"*"}})
	if err := e.meter.SetLimits(context.Background(), p.KeyID, usage.Limits{RPM: 1}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if w, body := serveFwd(e, p, "POST", "/v1/chat/completions", `{"model":"Gemma"}`); w.Code != 200 {
			t.Fatalf("request %d: %d %s", i, w.Code, body)
		}
		e.upstream()
	}
	tot, err := e.meter.Totals(context.Background(), p.KeyID)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range tot {
		if u[usage.UnitTokensOut] != 0 || u[usage.UnitRequests] != 0 {
			t.Fatalf("a worker recorded usage: %v", tot)
		}
	}
	// Still only its own models: a model it doesn't serve is not found.
	if w, _ := serveFwd(e, p, "POST", "/v1/chat/completions", `{"model":"Nope"}`); w.Code != 404 {
		t.Fatalf("model the worker doesn't serve: %d", w.Code)
	}
}

// A path mount that lives on a worker would share this gateway's origin (and
// cookies) with the owner's other apps: it is only served on its own
// subdomain, and a path request gets a plain explanation.
func TestWorkerMountsNeedTheirOwnAddress(t *testing.T) {
	f := &workerRemote{fakeRemote: fakeRemote{mounts: map[string]string{"workerapp": "nW", "memberapp": "nB"}}}
	e := newEnv(t)
	e.gw.d.Remote = f
	k := e.key(auth.Grants{Mounts: []string{"*"}})

	// By path: refused with words, nothing reaches the worker.
	res, body := e.do("GET", "/workerapp/page", k, "", "Accept", "text/html")
	if res.StatusCode != 404 || !strings.Contains(body, "Web apps on workers need their own address. Set a base domain in Settings") ||
		!strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("path mount on a worker: %d %q %v", res.StatusCode, body, res.Header)
	}
	res, body = e.do("GET", "/workerapp/api", k, "")
	if res.StatusCode != 404 || !strings.Contains(body, "worker_mount_needs_domain") {
		t.Fatalf("path mount on a worker, as an API: %d %q", res.StatusCode, body)
	}
	if f.reached != 0 {
		t.Fatalf("the worker was asked %d times", f.reached)
	}
	// By its own subdomain: forwarded (and counted here).
	res, _ = e.do("GET", "/page", k, "", "Host", "workerapp.llm.test")
	if res.StatusCode != 200 || f.reached != 1 {
		t.Fatalf("subdomain mount on a worker: %d, reached %d", res.StatusCode, f.reached)
	}
	// A member's mount is unaffected.
	if res, body := e.do("GET", "/memberapp/page", k, ""); res.StatusCode != 200 || body != "remote" {
		t.Fatalf("path mount on a member: %d %q", res.StatusCode, body)
	}
}

// cachedRemote is a worker whose answers report cached prompt tokens.
type cachedRemote struct{ workerRemote }

func (f *cachedRemote) ForwardWith(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal, modify func(*http.Response) error) {
	res := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"Hi"}}],"usage":{"prompt_tokens":100,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":80}}}`))}
	if modify != nil {
		modify(res)
	}
	w.Header().Set("Content-Type", "application/json")
	io.Copy(w, res.Body)
	res.Body.Close()
}

// The same model costs what the computer that served it charges: traffic
// forwarded to a worker is priced with the worker's prices, not this one's.
func TestWorkerTrafficIsPricedByTheTargetComputer(t *testing.T) {
	f := &workerRemote{fakeRemote: fakeRemote{models: map[string]string{"Remote-Only": "nW"}}}
	e := newEnv(t)
	e.gw.d.Remote = f
	e.gw.d.Pricing = func() usage.Pricing {
		return usage.Pricing{Computers: map[string]usage.ComputerPricing{
			"me": {Models: usage.ModelPrices{"*": {"tokens_out": 1}}},
			"nW": {Models: usage.ModelPrices{"Remote-*": {"tokens_out": 10}}},
		}}
	}
	k := e.key(auth.Grants{Models: []string{"*"}})
	id := keyID(t, e, k)
	if res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Remote-Only"}`); res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	tot, _ := e.meter.Totals(context.Background(), id)
	if got := tot["day"][usage.UnitCost]; got != 30 { // 3 tokens at the worker's 10
		t.Fatalf("cost = %v, want 30 (3 output tokens at the worker's price)", got)
	}
}

// Cached prompt tokens are their own unit: they are not counted as input
// tokens, are priced on their own and can be limited on their own.
func TestCachedTokensAreTheirOwnUnit(t *testing.T) {
	f := &cachedRemote{workerRemote{fakeRemote: fakeRemote{models: map[string]string{"Remote-Only": "nW"}}}}
	e := newEnv(t)
	e.gw.d.Remote = f
	e.gw.d.Pricing = func() usage.Pricing {
		return usage.Pricing{Computers: map[string]usage.ComputerPricing{
			"nW": {Models: usage.ModelPrices{"*": {"tokens_in": 1, "tokens_cached": 0.01, "tokens_out": 2}}},
		}}
	}
	k := e.key(auth.Grants{Models: []string{"*"}})
	id := keyID(t, e, k)
	if err := e.meter.SetLimits(context.Background(), id, usage.Limits{Quotas: []usage.Quota{{Unit: usage.UnitTokensCached, Period: "day", Max: 100}}}); err != nil {
		t.Fatal(err)
	}
	if res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Remote-Only"}`); res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	tot, _ := e.meter.Totals(context.Background(), id)
	d := tot["day"]
	if d[usage.UnitTokensIn] != 20 || d[usage.UnitTokensCached] != 80 || d[usage.UnitTokensOut] != 3 {
		t.Fatalf("units = %v, want 20 fresh in, 80 cached, 3 out", d)
	}
	if want := 20*1 + 80*0.01 + 3*2; d[usage.UnitCost] < want-1e-9 || d[usage.UnitCost] > want+1e-9 {
		t.Fatalf("cost = %v, want %v", d[usage.UnitCost], want)
	}
	// 80 of 100 cached tokens used: one more request is fine, then the cap bites.
	if res, _ := e.do("POST", "/v1/chat/completions", k, `{"model":"Remote-Only"}`); res.StatusCode != 200 {
		t.Fatalf("second request: %d", res.StatusCode)
	}
	if res, body := e.do("POST", "/v1/chat/completions", k, `{"model":"Remote-Only"}`); res.StatusCode != 429 || !strings.Contains(body, "cached input tokens") {
		t.Fatalf("third request: %d %s", res.StatusCode, body)
	}
}

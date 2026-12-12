package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/expr"
)

// TestMain doubles as a portable helper process: when LLBOX_ACTION_HELPER is
// set the test binary acts according to its arguments instead of running tests.
func TestMain(m *testing.M) {
	if os.Getenv("LLBOX_ACTION_HELPER") != "" {
		helper(os.Args[1:])
		return
	}
	// The race runtime sleeps 1s at exit; helper children inherit this to skip it.
	if os.Getenv("GORACE") == "" {
		os.Setenv("GORACE", "atexit_sleep_ms=0")
	}
	os.Exit(m.Run())
}

func helper(args []string) {
	if len(args) == 0 {
		os.Exit(0)
	}
	switch args[0] {
	case "args":
		for _, a := range args[1:] {
			fmt.Println("ARG:" + strconv.Quote(a))
		}
	case "exit":
		n, _ := strconv.Atoi(args[1])
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(n)
	case "sleep":
		time.Sleep(time.Minute)
	case "flood":
		line := strings.Repeat("x", 1023) + "\n"
		for i := 0; i < 5000; i++ {
			fmt.Print(line)
		}
		fmt.Println("END")
	case "env":
		fmt.Println("V=" + os.Getenv(args[1]))
	case "both":
		fmt.Fprintln(os.Stdout, "to-stdout")
		fmt.Fprintln(os.Stderr, "to-stderr")
	}
	os.Exit(0)
}

type fakeHost struct {
	mu       sync.Mutex
	allowURL func(*url.URL) error
	allowEx  func([]string) error
	builtins []Builtin
	urls     []string
	execs    [][]string
	bErr     error
}

func (h *fakeHost) Builtin(_ context.Context, b Builtin) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.builtins = append(h.builtins, b)
	return "did " + b.Name, h.bErr
}
func (h *fakeHost) AllowURL(u *url.URL) error {
	h.mu.Lock()
	h.urls = append(h.urls, u.String())
	h.mu.Unlock()
	if h.allowURL != nil {
		return h.allowURL(u)
	}
	return nil
}
func (h *fakeHost) AllowExec(argv []string) error {
	h.mu.Lock()
	h.execs = append(h.execs, append([]string(nil), argv...))
	h.mu.Unlock()
	if h.allowEx != nil {
		return h.allowEx(argv)
	}
	return nil
}

func parseYAML(t *testing.T, src string) ([]Action, error) {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	return Parse(*doc.Content[0])
}

func mustParse(t *testing.T, src string) []Action {
	t.Helper()
	l, err := parseYAML(t, src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return l
}

func helperExec(args ...string) string {
	exe, _ := os.Executable()
	q := func(s string) string { return strconv.Quote(s) }
	parts := []string{q(exe)}
	for _, a := range args {
		parts = append(parts, q(a))
	}
	return "{ argv: [" + strings.Join(parts, ", ") + "], env: { LLBOX_ACTION_HELPER: \"1\" }, dir: \".\" }"
}

func TestParseGood(t *testing.T) {
	l := mustParse(t, `
free:
  label: Free VRAM
  icon: memory
  confirm: true
  output: json
  http: { method: post, url: "http://127.0.0.1:${{ port }}/free", json: { a: [1, "${{ inputs.x }}"], b: true }, timeout: 5s, expect: [200, 204] }
lora:
  label: LoRA
  confirm: "Really?"
  inputs:
    scale: { type: number, min: 0, max: 2, step: 0.05, default: 1 }
    mode: { type: choice, options: [a, { value: 2, label: Two }], required: true }
  hidden: true
  exec: { argv: [bin, -m, "${{ inputs.scale }}"], timeout: 10m }
rl:
  label: Reload
  builtin: { name: profile.set, args: { profile: "${{ inputs.p }}" } }
seq:
  label: Both
  sequence: [free, rl]
low:
  type: toggle
  label: Low
  state: { exec: { argv: [nvidia-smi] }, match: 'Power\s*:\s*200' }
  on: { exec: { argv: [nvidia-smi, -pl, "200"] } }
  off: { exec: [nvidia-smi, -pl, "350"] }
`)
	if len(l) != 5 {
		t.Fatalf("got %d actions", len(l))
	}
	free := Find(l, "free")
	if free.Confirm != "Are you sure?" || free.Output != "json" || free.Step.HTTP.Method != "POST" ||
		free.Step.HTTP.Timeout != 5*time.Second || len(free.Step.HTTP.Expect) != 2 {
		t.Fatalf("free: %+v %+v", free, free.Step.HTTP)
	}
	lora := Find(l, "lora")
	if lora.Confirm != "Really?" || !lora.Hidden || lora.Step.Exec.Timeout != 10*time.Minute ||
		lora.Inputs[0].Default != 1.0 || *lora.Inputs[0].Max != 2 || len(lora.Inputs[1].Options) != 2 ||
		lora.Inputs[1].Options[1].Value != 2.0 || !lora.Inputs[1].Required {
		t.Fatalf("lora: %+v", lora)
	}
	if Find(l, "free").Output != "json" || Find(l, "rl").Output != "toast" {
		t.Fatal("output defaults")
	}
	low := Find(l, "low")
	if low.Type != "toggle" || low.State.Match == "" || low.On.Exec == nil || low.Off.Exec.Argv[2] != "350" {
		t.Fatalf("low: %+v", low)
	}
	if got := Find(l, "seq").Step.Sequence; len(got) != 2 {
		t.Fatalf("seq %v", got)
	}
	if Find(l, "nope") != nil {
		t.Fatal("Find")
	}
}

func TestParseZeroAndEmpty(t *testing.T) {
	if l, err := Parse(yaml.Node{}); l != nil || err != nil {
		t.Fatal("zero node")
	}
	var n yaml.Node
	_ = yaml.Unmarshal([]byte("null"), &n)
	if l, err := Parse(*n.Content[0]); l != nil || err != nil {
		t.Fatalf("null: %v %v", l, err)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"not mapping", "- a", "expected a mapping"},
		{"bad name", "'-x': {label: X, exec: {argv: [a]}}", "invalid action name"},
		{"no label", "a: { exec: { argv: [x] } }", "label: required"},
		{"unknown key", "a: { label: A, exec: { argv: [x] }, bogus: 1 }", "unknown field"},
		{"unknown exec key", "a: { label: A, exec: { argv: [x], shell: true } }", "a.exec.shell: unknown field"},
		{"no step", "a: { label: A }", "exactly one of"},
		{"two steps", "a: { label: A, exec: {argv: [x]}, http: {url: 'http://x'} }", "exactly one of"},
		{"bad template", `a: { label: A, exec: { argv: ["${{ 1 + }}"] } }`, "a.exec.argv[0]"},
		{"bad url template", `a: { label: A, http: { url: "${{ " } }`, "a.http.url"},
		{"missing url", "a: { label: A, http: { method: GET } }", "url: required"},
		{"bad method", "a: { label: A, http: { url: 'http://x', method: TRACE } }", "invalid method"},
		{"json and body", "a: { label: A, http: { url: 'http://x', json: {a: 1}, body: x } }", "either json or body"},
		{"bad json template", `a: { label: A, http: { url: 'http://x', json: { a: ["${{ ( }}"] } } }`, "a.http.json.a[0]"},
		{"http timeout max", "a: { label: A, http: { url: 'http://x', timeout: 11m } }", "exceeds the maximum"},
		{"exec timeout max", "a: { label: A, exec: { argv: [x], timeout: 2h } }", "exceeds the maximum"},
		{"bad duration", "a: { label: A, exec: { argv: [x], timeout: soon } }", "invalid duration"},
		{"bad expect", "a: { label: A, http: { url: 'http://x', expect: [99] } }", "HTTP status"},
		{"empty argv", "a: { label: A, exec: { argv: [] } }", "non-empty list"},
		{"argv string", "a: { label: A, exec: { argv: 'ls -l' } }", "non-empty list"},
		{"empty exe", "a: { label: A, exec: { argv: [''] } }", "executable must not be empty"},
		{"missing argv", "a: { label: A, exec: { dir: . } }", "argv: required"},
		{"bad env name", "a: { label: A, exec: { argv: [x], env: { 'A=B': c } } }", "invalid environment variable"},
		{"builtin name", "a: { label: A, builtin: { name: 'Bad Name' } }", "invalid builtin name"},
		{"builtin missing", "a: { label: A, builtin: { args: {} } }", "name: required"},
		{"bad output", "a: { label: A, output: pdf, exec: {argv: [x]} }", "invalid output"},
		{"bad type", "a: { label: A, type: slider, exec: {argv: [x]} }", "invalid type"},
		{"input no type", "a: { label: A, exec: {argv: [x]}, inputs: { n: { label: N } } }", "type: required"},
		{"input bad type", "a: { label: A, exec: {argv: [x]}, inputs: { n: { type: path } } }", "invalid input type"},
		{"input bad name", "a: { label: A, exec: {argv: [x]}, inputs: { 'a-b': { type: text } } }", "invalid input name"},
		{"choice no options", "a: { label: A, exec: {argv: [x]}, inputs: { n: { type: choice } } }", "need options"},
		{"options on text", "a: { label: A, exec: {argv: [x]}, inputs: { n: { type: text, options: [a] } } }", "only valid for choice"},
		{"min>max", "a: { label: A, exec: {argv: [x]}, inputs: { n: { type: number, min: 5, max: 1 } } }", "min is greater"},
		{"bad default", "a: { label: A, exec: {argv: [x]}, inputs: { n: { type: number, max: 1, default: 5 } } }", "at most"},
		{"unknown seq", "a: { label: A, sequence: [zzz] }", `unknown action "zzz"`},
		{"seq cycle", "a: { label: A, sequence: [b] }\nb: { label: B, sequence: [a] }", "sequence cycle"},
		{"self cycle", "a: { label: A, sequence: [a] }", "sequence cycle"},
		{"seq empty", "a: { label: A, sequence: [] }", "non-empty list"},
		{"toggle missing", "a: { label: A, type: toggle }", "state: required"},
		{"toggle no on", "a: { label: A, type: toggle, state: { exec: {argv: [x]}, match: y }, off: {exec: {argv: [x]}} }", "on: required"},
		{"toggle plain step", "a: { label: A, type: toggle, exec: {argv: [x]}, state: { exec: {argv: [x]}, match: y }, on: {exec: {argv: [x]}}, off: {exec: {argv: [x]}} }", "toggles use state/on/off"},
		{"toggle seq step", "a: { label: A, type: toggle, state: { exec: {argv: [x]}, match: y }, on: {sequence: [a]}, off: {exec: {argv: [x]}} }", "unknown field"},
		{"probe no rule", "a: { label: A, type: toggle, state: { exec: {argv: [x]} }, on: {exec: {argv: [x]}}, off: {exec: {argv: [x]}} }", "needs match"},
		{"probe bad regex", "a: { label: A, type: toggle, state: { exec: {argv: [x]}, match: '(' }, on: {exec: {argv: [x]}}, off: {exec: {argv: [x]}} }", "invalid regex"},
		{"probe path no equals", "a: { label: A, type: toggle, state: { exec: {argv: [x]}, path: '$.a' }, on: {exec: {argv: [x]}}, off: {exec: {argv: [x]}} }", "path needs equals"},
		{"probe bad path", "a: { label: A, type: toggle, state: { exec: {argv: [x]}, path: 'a', equals: b }, on: {exec: {argv: [x]}}, off: {exec: {argv: [x]}} }", "invalid path"},
		{"state on button", "a: { label: A, exec: {argv: [x]}, on: {exec: {argv: [x]}} }", "only valid for type: toggle"},
		{"dup key", "a: { label: A, label: B, exec: {argv: [x]} }", "duplicate key"},
		{"seq refs toggle", "t: { label: T, type: toggle, state: { exec: {argv: [x]}, match: y }, on: {exec: {argv: [x]}}, off: {exec: {argv: [x]}} }\ns: { label: S, sequence: [t] }", "is a toggle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseYAML(t, c.src)
			if err == nil {
				t.Fatal("expected error")
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("not a ParseError: %T", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q lacks %q", err, c.want)
			}
		})
	}
}

func TestParseLineNumbers(t *testing.T) {
	_, err := parseYAML(t, "a:\n  label: A\n  exec: { argv: [x] }\nb:\n  label: B\n  bogus: 1\n  exec: { argv: [x] }\n")
	if err == nil || !strings.Contains(err.Error(), "line 6:") {
		t.Fatalf("got %v", err)
	}
}

func TestParseManyProblems(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, "a%d: { label: A }\n", i)
	}
	_, err := parseYAML(t, b.String())
	var pe *ParseError
	if !errors.As(err, &pe) || len(pe.Problems) > maxProblems+1 || !strings.Contains(pe.Problems[len(pe.Problems)-1], "more problems") {
		t.Fatalf("got %v", err)
	}
}

func TestCoerceInputs(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	a := &Action{Inputs: []Input{
		{Name: "n", Type: "number", Min: f(0), Max: f(10), Default: 1.0},
		{Name: "t", Type: "text"},
		{Name: "b", Type: "bool"},
		{Name: "c", Type: "choice", Options: []Option{{Value: "x"}, {Value: 2.0}}},
		{Name: "s", Type: "secret", Required: true},
	}}
	ok := func(given map[string]any) map[string]any {
		t.Helper()
		out, err := CoerceInputs(a, given)
		if err != nil {
			t.Fatalf("%v: %v", given, err)
		}
		return out
	}
	bad := func(given map[string]any, field string) {
		t.Helper()
		_, err := CoerceInputs(a, given)
		var ie *InputError
		if !errors.As(err, &ie) || ie.Field != field {
			t.Fatalf("%v: got %v want field %s", given, err, field)
		}
	}
	out := ok(map[string]any{"s": "k"})
	if out["n"] != 1.0 || out["t"] != "" || out["b"] != false || out["c"] != nil || out["s"] != "k" {
		t.Fatalf("defaults: %v", out)
	}
	out = ok(map[string]any{"s": "k", "n": "2.5", "b": "true", "c": json.Number("2"), "t": 7.0})
	if out["n"] != 2.5 || out["b"] != true || out["c"] != 2.0 || out["t"] != "7" {
		t.Fatalf("coerced: %v", out)
	}
	out = ok(map[string]any{"s": "k", "n": 3, "c": "x"})
	if out["n"] != 3.0 || out["c"] != "x" {
		t.Fatalf("%v", out)
	}
	out = ok(map[string]any{"s": "k", "n": ""}) // empty field = default
	if out["n"] != 1.0 {
		t.Fatalf("%v", out)
	}
	bad(map[string]any{}, "s")
	bad(map[string]any{"s": ""}, "s")
	bad(map[string]any{"s": "k", "zzz": 1}, "zzz")
	bad(map[string]any{"s": "k", "n": "abc"}, "n")
	bad(map[string]any{"s": "k", "n": -1}, "n")
	bad(map[string]any{"s": "k", "n": 11.0}, "n")
	bad(map[string]any{"s": "k", "n": "NaN"}, "n")
	bad(map[string]any{"s": "k", "n": true}, "n")
	bad(map[string]any{"s": "k", "b": "maybe"}, "b")
	bad(map[string]any{"s": "k", "b": 5.0}, "b")
	bad(map[string]any{"s": "k", "c": "y"}, "c")
	bad(map[string]any{"s": "k", "c": []any{"x"}}, "c")
	bad(map[string]any{"s": "k", "t": "a\x00b"}, "t")
	bad(map[string]any{"s": "k", "t": map[string]any{}}, "t")
	bad(map[string]any{"s": "k", "t": strings.Repeat("a", maxTextInput+1)}, "t")
	if _, err := CoerceInputs(nil, nil); err == nil {
		t.Fatal("nil action")
	}
}

func TestJSONPath(t *testing.T) {
	doc := map[string]any{"a": map[string]any{"b": []any{1.0, 2.0, "z"}}, "s": "héllo", "k.k": 1.0}
	cases := []struct {
		path string
		want any
		ok   bool
		err  bool
	}{
		{"$", doc, true, false},
		{"$.a.b[1]", 2.0, true, false},
		{"$.a.b[-1]", "z", true, false},
		{"$.a.b.length", 3.0, true, false},
		{"$.s.length", 5.0, true, false},
		{`$["k.k"]`, 1.0, true, false},
		{"$.a.nope", nil, false, false},
		{"$.a.b[9]", nil, false, false},
		{"$.s.x", nil, false, false},
		{"a.b", nil, false, true},
		{"$.a[", nil, false, true},
		{"$.a[x]", nil, false, true},
		{"$..a", nil, false, true},
		{"$ a", nil, false, true},
	}
	for _, c := range cases {
		got, ok, err := jsonPath(doc, c.path)
		if (err != nil) != c.err || ok != c.ok {
			t.Errorf("%s: got %v %v %v", c.path, got, ok, err)
			continue
		}
		if c.ok && fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: got %v want %v", c.path, got, c.want)
		}
	}
	if v, ok, _ := jsonPath(doc, "$.a.b[*]"); !ok || len(v.([]any)) != 3 {
		t.Fatal("wildcard")
	}
}

func newRunner(h *fakeHost) *Runner { return &Runner{Host: h} }

func TestHTTPRun(t *testing.T) {
	var got struct {
		method, ct, auth, path, body string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.ct, got.auth, got.path, got.body = r.Method, r.Header.Get("Content-Type"), r.Header.Get("X-Key"), r.URL.Path, string(b)
		w.Write([]byte(`{"ok":true,"n":3}`))
	}))
	defer srv.Close()
	l := mustParse(t, `
set:
  label: Set
  output: json
  inputs:
    scale: { type: number, default: 1 }
    name: { type: text }
    on: { type: bool }
  http:
    url: "${{ base }}/lora"
    headers: { X-Key: "k-${{ inputs.name }}" }
    json: { scale: "${{ inputs.scale }}", label: "n=${{ inputs.name }}", on: "${{ inputs.on }}", fixed: [1, true, null], nested: { v: "${{ inputs.scale }}" } }
`)
	host := &fakeHost{}
	res, err := newRunner(host).Run(context.Background(), l, &l[0], expr.Env{"base": srv.URL}, map[string]any{"scale": "1.5", "name": "bob", "on": true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.ct != "application/json" || got.auth != "k-bob" || got.path != "/lora" {
		t.Fatalf("request: %+v", got)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(got.body), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["scale"] != 1.5 || sent["label"] != "n=bob" || sent["on"] != true ||
		sent["nested"].(map[string]any)["v"] != 1.5 || len(sent["fixed"].([]any)) != 3 {
		t.Fatalf("json body: %s", got.body)
	}
	if res.Status != 200 || res.Output != "json" || res.JSON.(map[string]any)["n"] != 3.0 {
		t.Fatalf("result: %+v", res)
	}
	if len(host.urls) != 1 || host.urls[0] != srv.URL+"/lora" {
		t.Fatalf("AllowURL calls %v", host.urls)
	}
	// toast output drops the JSON value
	l[0].Output = "toast"
	res, _ = newRunner(host).Run(context.Background(), l, &l[0], expr.Env{"base": srv.URL}, nil, nil, nil)
	if res.JSON != nil {
		t.Fatal("json kept for toast")
	}
}

func TestHTTPInstallInputsRemainAvailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(r.URL.Path))
	}))
	defer srv.Close()
	l := mustParse(t, `
a:
  label: A
  inputs: { x: { type: text, default: mine } }
  http: { method: GET, url: "${{ base }}/${{ inputs.x }}/${{ install.inputs.x }}" }
`)
	env := expr.Env{"base": srv.URL, "inputs": map[string]any{"x": "theirs"}}
	res, err := newRunner(&fakeHost{}).Run(context.Background(), l, &l[0], env, nil, nil, nil)
	if err != nil || res.Text != "/mine/theirs" {
		t.Fatalf("%v %+v", err, res)
	}
	if env["inputs"].(map[string]any)["x"] != "theirs" {
		t.Fatal("caller env mutated")
	}
}

func TestHTTPMethodsBodyExpect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/teapot" {
			w.WriteHeader(418)
		}
		if r.URL.Path == "/bad" {
			w.WriteHeader(500)
			w.Write([]byte("kaboom"))
			return
		}
		fmt.Fprintf(w, "%s %s", r.Method, b)
	}))
	defer srv.Close()
	l := mustParse(t, `
put: { label: P, http: { method: put, url: "${{ b }}/x", body: "v=${{ v }}" } }
teapot: { label: T, http: { method: GET, url: "${{ b }}/teapot", expect: [418] } }
teapot2: { label: T, http: { method: GET, url: "${{ b }}/teapot" } }
bad: { label: B, http: { method: GET, url: "${{ b }}/bad" } }
`)
	r := newRunner(&fakeHost{})
	env := expr.Env{"b": srv.URL, "v": "a b&c"}
	res, err := r.Run(context.Background(), l, Find(l, "put"), env, nil, nil, nil)
	if err != nil || res.Text != "PUT v=a b&c" {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := r.Run(context.Background(), l, Find(l, "teapot"), env, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if res, err := r.Run(context.Background(), l, Find(l, "teapot2"), env, nil, nil, nil); err == nil || res.Status != 418 {
		t.Fatalf("expected status error, got %v", err)
	}
	res, err = r.Run(context.Background(), l, Find(l, "bad"), env, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "kaboom") || res.Status != 500 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestHTTPPolicy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hi")) }))
	defer srv.Close()
	l := mustParse(t, `a: { label: A, http: { method: GET, url: "${{ u }}" } }`)
	run := func(h *fakeHost, u string) error {
		_, err := newRunner(h).Run(context.Background(), l, &l[0], expr.Env{"u": u}, nil, nil, nil)
		return err
	}
	deny := &fakeHost{allowURL: func(*url.URL) error { return errors.New("nope") }}
	if err := run(deny, srv.URL); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("AllowURL not enforced: %v", err)
	}
	for _, u := range []string{"file:///etc/passwd", "ftp://x/y", "//x/y", "http://", "http://user:pw@127.0.0.1/", "relative"} {
		if err := run(&fakeHost{}, u); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
	if err := (&Runner{}).runErr(l, "x"); err == nil {
		t.Fatal("nil host must refuse")
	}
}

func (r *Runner) runErr(l []Action, u string) error {
	_, err := r.Run(context.Background(), l, &l[0], expr.Env{"u": u}, nil, nil, nil)
	return err
}

func TestHTTPRedirects(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("LEAK")) }))
	defer other.Close()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("fine")) })
	mux.HandleFunc("/same", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", 302) })
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 302) })
	mux.HandleFunc("/blocked", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/secret", 302) })
	mux.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("SECRET")) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 302) })
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "file:///etc/passwd", 302) })
	srv = httptest.NewServer(mux)
	defer srv.Close()
	l := mustParse(t, `a: { label: A, http: { method: GET, url: "${{ srv }}${{ p }}" } }`)
	host := &fakeHost{allowURL: func(u *url.URL) error {
		if u.Path == "/secret" {
			return errors.New("secret path denied")
		}
		return nil
	}}
	run := func(p string) (*Result, error) {
		return newRunner(host).Run(context.Background(), l, &l[0], expr.Env{"srv": srv.URL, "p": p}, nil, nil, nil)
	}
	if res, err := run("/same"); err != nil || res.Text != "fine" {
		t.Fatalf("same-host redirect: %v %+v", err, res)
	}
	if res, err := run("/other"); err == nil || !strings.Contains(err.Error(), "different host") {
		t.Fatalf("cross-host: %v %+v", err, res)
	}
	if _, err := run("/blocked"); err == nil || !strings.Contains(err.Error(), "secret path denied") {
		t.Fatalf("hop AllowURL: %v", err)
	}
	if _, err := run("/loop"); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("loop: %v", err)
	}
	if _, err := run("/file"); err == nil {
		t.Fatal("file redirect followed")
	}
	// AllowURL saw the hop.
	seen := false
	for _, u := range host.urls {
		if strings.HasSuffix(u, "/secret") {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("AllowURL calls %v", host.urls)
	}
}

func TestHTTPTimeoutAndBounds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case <-time.After(5 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		w.Write([]byte(strings.Repeat("a", maxFetchBytes+1000)))
	}))
	defer srv.Close()
	l := mustParse(t, `
slow: { label: S, http: { method: GET, url: "${{ b }}/slow", timeout: 300ms } }
big: { label: B, http: { method: GET, url: "${{ b }}/big" } }
`)
	r := newRunner(&fakeHost{})
	env := expr.Env{"b": srv.URL}
	start := time.Now()
	_, err := r.Run(context.Background(), l, Find(l, "slow"), env, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
	res, err := r.Run(context.Background(), l, Find(l, "big"), env, nil, nil, nil)
	if err != nil || len(res.Text) != maxTextBytes || res.JSON != nil {
		t.Fatalf("big: %v len=%d", err, len(res.Text))
	}
	if _, _, err := r.Fetch(context.Background(), Find(l, "big").Step, env); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("Fetch bound: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Run(ctx, l, Find(l, "slow"), env, nil, nil, nil); err == nil {
		t.Fatal("cancelled ctx ran")
	}
}

func TestExecArgvHostile(t *testing.T) {
	hostile := []string{
		"a b", "it's", `say "hi"`, "x; rm -rf /", "$(touch /tmp/pwned)", "`id`", "a && b", "| cat", "> /tmp/x",
		"-rf", "--flag=1 --other", "*", "~", "${HOME}", "line1\nline2", "", "  lead", "%PATH%", "^&|",
	}
	l := mustParse(t, "a:\n  label: A\n  inputs: { v: { type: text } }\n  output: log\n  exec: "+
		strings.Replace(helperExec("args", "pre-${{ inputs.v }}", "${{ inputs.v }}"), "dir: \".\"", "dir: \"\"", 1)+"\n")
	h := &fakeHost{}
	r := newRunner(h)
	for _, v := range hostile {
		h.execs = nil
		res, err := r.Run(context.Background(), l, &l[0], nil, map[string]any{"v": v}, nil, nil)
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if len(h.execs) != 1 || len(h.execs[0]) != 4 || h.execs[0][2] != "pre-"+v || h.execs[0][3] != v {
			t.Fatalf("%q: argv %q", v, h.execs)
		}
		// Multi-line values appear quoted by the helper; check exact round trip.
		want := "ARG:" + strconv.Quote("pre-"+v) + "\nARG:" + strconv.Quote(v) + "\n"
		if !strings.HasSuffix(strings.ReplaceAll(res.Text, "\r\n", "\n"), want) {
			t.Fatalf("%q: output %q want suffix %q", v, res.Text, want)
		}
	}
	// NUL bytes are refused by input coercion and by exec itself.
	if _, err := r.Run(context.Background(), l, &l[0], nil, map[string]any{"v": "a\x00b"}, nil, nil); err == nil {
		t.Fatal("NUL accepted")
	}
}

func TestExecNoShellInterpretationOfArgv0(t *testing.T) {
	l := mustParse(t, "a: { label: A, exec: { argv: ['echo hi && id'] } }")
	_, err := newRunner(&fakeHost{}).Run(context.Background(), l, &l[0], nil, nil, nil, nil)
	if err == nil {
		t.Fatal("a shell command line must not run as an executable name")
	}
}

func TestExecResultsAndFailures(t *testing.T) {
	l := mustParse(t, `
ok: { label: OK, output: log, exec: `+helperExec("both")+` }
fail: { label: F, exec: `+helperExec("exit", "3")+` }
env: { label: E, exec: { argv: ["${{ exe }}", env, MYVAR], env: { LLBOX_ACTION_HELPER: "1", MYVAR: "v-${{ n }}" } } }
missing: { label: M, exec: { argv: ["/definitely/not/here"] } }
`)
	exe, _ := os.Executable()
	env := expr.Env{"exe": exe, "n": 7.0}
	r := newRunner(&fakeHost{})
	var lines []string
	res, err := r.Run(context.Background(), l, Find(l, "ok"), env, nil, nil, func(s string) { lines = append(lines, s) })
	if err != nil || !strings.Contains(res.Text, "to-stdout") || !strings.Contains(res.Text, "to-stderr") || res.Output != "log" {
		t.Fatalf("%v %+v", err, res)
	}
	joined := strings.Join(lines, "|")
	if !strings.Contains(joined, "to-stdout") || !strings.Contains(joined, "to-stderr") {
		t.Fatalf("logf lines: %v", lines)
	}
	res, err = r.Run(context.Background(), l, Find(l, "fail"), env, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "boom") || !strings.Contains(res.Text, "boom") {
		t.Fatalf("fail: %v %+v", err, res)
	}
	res, err = r.Run(context.Background(), l, Find(l, "env"), env, nil, nil, nil)
	if err != nil || strings.TrimSpace(res.Text) != "V=v-7" {
		t.Fatalf("env: %v %+v", err, res)
	}
	if _, err := r.Run(context.Background(), l, Find(l, "missing"), env, nil, nil, nil); err == nil {
		t.Fatal("missing binary succeeded")
	}
}

func TestExecTimeoutAndCancel(t *testing.T) {
	l := mustParse(t, `
slow: { label: S, exec: { argv: ["${{ exe }}", sleep], env: { LLBOX_ACTION_HELPER: "1" }, timeout: 300ms } }
long: { label: L, exec: { argv: ["${{ exe }}", sleep], env: { LLBOX_ACTION_HELPER: "1" } } }
`)
	exe, _ := os.Executable()
	env := expr.Env{"exe": exe}
	r := newRunner(&fakeHost{})
	start := time.Now()
	_, err := r.Run(context.Background(), l, Find(l, "slow"), env, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, err = r.Run(ctx, l, Find(l, "long"), env, nil, nil, nil)
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}
}

func TestExecOutputBounded(t *testing.T) {
	l := mustParse(t, "a: { label: A, output: log, exec: "+helperExec("flood")+" }")
	res, err := newRunner(&fakeHost{}).Run(context.Background(), l, &l[0], nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Text) > maxTextBytes || !strings.HasSuffix(strings.TrimSpace(res.Text), "END") {
		t.Fatalf("len=%d tail=%q", len(res.Text), res.Text[max(0, len(res.Text)-10):])
	}
}

func TestExecPolicy(t *testing.T) {
	l := mustParse(t, "a: { label: A, exec: { argv: [sudo, reboot] } }")
	h := &fakeHost{allowEx: func(argv []string) error {
		if argv[0] == "sudo" {
			return errors.New("sudo needs approval")
		}
		return nil
	}}
	if _, err := newRunner(h).Run(context.Background(), l, &l[0], nil, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "needs approval") {
		t.Fatalf("got %v", err)
	}
	if _, err := (&Runner{}).Run(context.Background(), l, &l[0], nil, nil, nil, nil); err == nil {
		t.Fatal("nil host ran exec")
	}
}

func TestBuiltinAndSequence(t *testing.T) {
	l := mustParse(t, `
rl: { label: R, builtin: { name: restart } }
prof: { label: P, inputs: { p: { type: text, default: fast } }, builtin: { name: profile.set, args: { profile: "${{ inputs.p }}" } } }
fail: { label: F, exec: `+helperExec("exit", "1")+` }
after: { label: After, builtin: { name: after } }
ok: { label: OK, sequence: [rl, prof] }
stops: { label: Stops, sequence: [rl, fail, after] }
outer: { label: Outer, inputs: { p: { type: text } }, sequence: [prof, ok] }
`)
	h := &fakeHost{}
	r := newRunner(h)
	res, err := r.Run(context.Background(), l, Find(l, "ok"), nil, nil, nil, nil)
	if err != nil || len(h.builtins) != 2 || h.builtins[0].Name != "restart" || h.builtins[1].Args["profile"] != "fast" {
		t.Fatalf("%v %+v %+v", err, res, h.builtins)
	}
	if !strings.Contains(res.Text, "did restart") || !strings.Contains(res.Text, "did profile.set") {
		t.Fatalf("text %q", res.Text)
	}
	h.builtins = nil
	var lines []string
	_, err = r.Run(context.Background(), l, Find(l, "stops"), nil, nil, nil, func(s string) { lines = append(lines, s) })
	if err == nil || len(h.builtins) != 1 {
		t.Fatalf("sequence did not stop: %v %v", err, h.builtins)
	}
	h.builtins = nil
	if _, err := r.Run(context.Background(), l, Find(l, "outer"), nil, map[string]any{"p": "slow"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if h.builtins[0].Args["profile"] != "slow" || h.builtins[1].Name != "restart" {
		t.Fatalf("input pass-through: %+v", h.builtins)
	}
	h.bErr = errors.New("host says no")
	if _, err := r.Run(context.Background(), l, Find(l, "rl"), nil, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "host says no") {
		t.Fatalf("builtin error: %v", err)
	}
	if _, err := (&Runner{}).Run(context.Background(), l, Find(l, "rl"), nil, nil, nil, nil); err == nil {
		t.Fatal("nil host ran builtin")
	}
	// Unknown input is rejected before anything runs.
	h.builtins = nil
	var ie *InputError
	if _, err := r.Run(context.Background(), l, Find(l, "rl"), nil, map[string]any{"zz": 1}, nil, nil); !errors.As(err, &ie) || len(h.builtins) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestSequenceDepthGuard(t *testing.T) {
	// Hand-built cyclic list (Parse would reject it) must not recurse forever.
	list := []Action{{Name: "a", Type: "button", Step: Step{Sequence: []string{"a"}}}}
	if _, err := newRunner(&fakeHost{}).Run(context.Background(), list, &list[0], nil, nil, nil, nil); err == nil {
		t.Fatal("expected depth error")
	}
}

func TestToggles(t *testing.T) {
	var state = "off"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/state":
			fmt.Fprintf(w, `{"mode":{"state":%q},"n":2}`, state)
		case "/set":
			b, _ := io.ReadAll(r.Body)
			state = strings.Trim(string(b), `"`)
		case "/err":
			w.WriteHeader(500)
		case "/text":
			fmt.Fprintf(w, "Power Limit : %s W", map[string]string{"on": "200", "off": "350"}[state])
		}
	}))
	defer srv.Close()
	l := mustParse(t, `
j:
  type: toggle
  label: J
  state: { http: { method: GET, url: "${{ b }}/state" }, path: "$.mode.state", equals: "on" }
  on: { http: { url: "${{ b }}/set", body: '"on"' } }
  off: { http: { url: "${{ b }}/set", body: '"off"' } }
n:
  type: toggle
  label: N
  state: { http: { method: GET, url: "${{ b }}/state" }, path: "$.n", equals: "2" }
  on: { builtin: { name: x } }
  off: { builtin: { name: y } }
rx:
  type: toggle
  label: RX
  state: { http: { method: GET, url: "${{ b }}/text" }, match: 'Limit\s*:\s*200' }
  on: { http: { url: "${{ b }}/set", body: '"on"' } }
  off: { http: { url: "${{ b }}/set", body: '"off"' } }
bad:
  type: toggle
  label: Bad
  state: { http: { method: GET, url: "${{ b }}/err" }, match: x }
  on: { builtin: { name: x } }
  off: { builtin: { name: y } }
ex:
  type: toggle
  label: Ex
  state: { exec: `+helperExec("both")+`, match: 'to-stdout' }
  on: { builtin: { name: x } }
  off: { builtin: { name: y } }
`)
	h := &fakeHost{}
	r := newRunner(h)
	env := expr.Env{"b": srv.URL}
	ctx := context.Background()
	tr, fl := true, false
	chk := func(name string, want bool) {
		t.Helper()
		got, err := r.State(ctx, Find(l, name), env)
		if err != nil || got != want {
			t.Fatalf("State(%s) = %v, %v; want %v", name, got, err, want)
		}
	}
	chk("j", false)
	chk("rx", false)
	chk("n", true)
	if _, err := r.Run(ctx, l, Find(l, "j"), env, nil, &tr, nil); err != nil {
		t.Fatal(err)
	}
	chk("j", true)
	chk("rx", true)
	if _, err := r.Run(ctx, l, Find(l, "rx"), env, nil, &fl, nil); err != nil {
		t.Fatal(err)
	}
	chk("j", false)
	chk("ex", true)
	if _, err := r.State(ctx, Find(l, "bad"), env); err == nil {
		t.Fatal("5xx probe must be an error")
	}
	if _, err := r.Run(ctx, l, Find(l, "j"), env, nil, nil, nil); err == nil {
		t.Fatal("toggle without target ran")
	}
	if _, err := r.Run(ctx, l, Find(l, "n"), env, nil, &tr, nil); err != nil || h.builtins[len(h.builtins)-1].Name != "x" {
		t.Fatalf("builtin on: %v %+v", err, h.builtins)
	}
	if _, err := r.Run(ctx, l, Find(l, "n"), env, nil, &fl, nil); err != nil || h.builtins[len(h.builtins)-1].Name != "y" {
		t.Fatal("builtin off")
	}
	btn := mustParse(t, "b: { label: B, builtin: { name: x } }")
	if _, err := r.Run(ctx, btn, &btn[0], nil, nil, &tr, nil); err == nil {
		t.Fatal("button run as toggle")
	}
	if _, err := r.State(ctx, &btn[0], nil); err == nil {
		t.Fatal("State on non-toggle")
	}
}

func TestFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		w.Write([]byte("nf"))
	}))
	defer srv.Close()
	r := newRunner(&fakeHost{})
	ctx := context.Background()
	body, status, err := r.Fetch(ctx, Step{HTTP: &HTTP{Method: "GET", URL: "${{ b }}/x"}}, expr.Env{"b": srv.URL})
	if err != nil || status != 404 || string(body) != "nf" {
		t.Fatalf("%v %d %q", err, status, body)
	}
	l := mustParse(t, "a: { label: A, exec: "+helperExec("both")+" }")
	body, code, err := r.Fetch(ctx, l[0].Step, nil)
	if err != nil || code != 0 || strings.TrimSpace(string(body)) != "to-stdout" {
		t.Fatalf("exec fetch: %v %d %q", err, code, body)
	}
	l = mustParse(t, "a: { label: A, exec: "+helperExec("exit", "4")+" }")
	if _, code, err := r.Fetch(ctx, l[0].Step, nil); err == nil || code != 4 {
		t.Fatalf("exec fail: %v %d", err, code)
	}
	if _, _, err := r.Fetch(ctx, Step{Builtin: &Builtin{Name: "x"}}, nil); err == nil {
		t.Fatal("builtin fetch")
	}
}

func TestTailWriter(t *testing.T) {
	var lines []string
	w := newTailWriter(10, func(s string) { lines = append(lines, s) })
	w.Write([]byte("hello\nwor"))
	w.Write([]byte("ld\r\nlast"))
	w.finish()
	if strings.Join(lines, "|") != "hello|world|last" {
		t.Fatalf("lines %v", lines)
	}
	if got := string(w.Bytes()); got != "ld\r\nlast"[:0]+got || len(got) > 10 {
		t.Fatalf("tail %q", got)
	}
	w2 := newTailWriter(4, nil)
	w2.Write([]byte(strings.Repeat("é", 100)))
	if b := w2.Bytes(); len(b) > 4 || !strings.HasPrefix(string(b), "é") && len(b) > 0 && b[0]&0xC0 == 0x80 {
		t.Fatalf("utf8 boundary %q", b)
	}
	if !w2.truncated() {
		t.Fatal("not truncated")
	}
}

func TestParseToneAndColor(t *testing.T) {
	l := mustParse(t, `
a1: { label: A1, tone: ok, builtin: { name: load } }
a2: { label: A2, tone: bad, builtin: { name: stop } }
a3: { label: A3, tone: warn, builtin: { name: free } }
a4: { label: A4, tone: accent, builtin: { name: restart } }
a5: { label: A5, tone: neutral, builtin: { name: unload } }
c1: { label: C1, color: green, builtin: { name: load } }
c2: { label: C2, color: red, builtin: { name: stop } }
c3: { label: C3, color: yellow, builtin: { name: free } }
c4: { label: C4, color: orange, builtin: { name: free } }
c5: { label: C5, color: blue, builtin: { name: restart } }
c6: { label: C6, color: purple, builtin: { name: restart } }
d0: { label: D0, builtin: { name: load } }
`)
	want := map[string]string{
		"a1": "ok", "a2": "bad", "a3": "warn", "a4": "accent", "a5": "neutral",
		"c1": "ok", "c2": "bad", "c3": "warn", "c4": "warn", "c5": "accent", "c6": "accent",
		"d0": "",
	}
	for name, w := range want {
		ac := Find(l, name)
		if ac == nil || ac.Tone != w {
			t.Fatalf("%s: got tone %q, want %q", name, ac.Tone, w)
		}
	}
	for _, bad := range []string{
		"a: { label: A, tone: rainbow, builtin: { name: load } }",
		"a: { label: A, color: chartreuse, builtin: { name: load } }",
		"a: { label: A, tone: ok, color: green, builtin: { name: load } }",
	} {
		if _, err := parseYAML(t, bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

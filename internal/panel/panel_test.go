package panel

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/store"
)

func node(t testing.TB, src string) yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(src), &n); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	return n
}

func parse(t *testing.T, src string) ([]Panel, error) {
	t.Helper()
	return Parse(node(t, src))
}

func TestParseGood(t *testing.T) {
	src := `
- { widget: tps }
- { widget: prompt-tester, size: wide, id: pt, title: Try }
- { widget: action-panel, actions: [free_vram, reload] }
- { widget: form, title: Quick image, action: run_workflow, render: image }
- { widget: value, title: Queue, source: { http: { path: /queue } }, extract: { path: "$.queue_running.length" }, render: stat, interval: 5s }
- { widget: value, source: { exec: { argv: [nvidia-smi, --x] } }, extract: { regex: '(\d+)' }, render: gauge, unit: "C", min: 0, max: 100 }
- { widget: markdown, text: "**Tips**" }
- { widget: link, title: Docs, url: https://example.com }
- { widget: embed, url: "http://127.0.0.1:8188/x" }
- { widget: custom, src: widgets/runner.html, size: full, permissions: [actions, proxy] }
`
	ps, err := parse(t, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 10 {
		t.Fatalf("got %d panels", len(ps))
	}
	if ps[0].ID != "tps-0" || ps[0].Size != "normal" || ps[1].ID != "pt" || ps[1].Size != "wide" {
		t.Errorf("ids/sizes: %+v %+v", ps[0], ps[1])
	}
	if ps[3].Config["render"] != "image" || ps[3].Config["action"] != "run_workflow" {
		t.Errorf("form: %v", ps[3].Config)
	}
	v := ps[4].Config
	if v["interval"] != "5s" || v["render"] != "stat" {
		t.Errorf("value: %v", v)
	}
	if got := v["source"].(map[string]any)["http"].(map[string]any)["method"]; got != "GET" {
		t.Errorf("method %v", got)
	}
	if ps[5].Config["interval"] != "10s" || ps[5].Config["min"] != 0.0 || ps[5].Config["max"] != 100.0 {
		t.Errorf("gauge: %v", ps[5].Config)
	}
	if !reflect.DeepEqual(ps[9].Config["permissions"], []string{"actions", "proxy"}) {
		t.Errorf("perms: %v", ps[9].Config)
	}
	if _, err := json.Marshal(ps); err != nil {
		t.Errorf("not JSON-able: %v", err)
	}
	if got := ActionRefs(ps); !reflect.DeepEqual(got, []string{"free_vram", "reload", "run_workflow"}) {
		t.Errorf("refs %v", got)
	}
}

func TestParseZero(t *testing.T) {
	for _, n := range []yaml.Node{{}, node(t, "null"), node(t, "")} {
		ps, err := Parse(n)
		if ps != nil || err != nil {
			t.Errorf("got %v %v", ps, err)
		}
	}
	ps, err := parse(t, "[]")
	if err != nil || len(ps) != 0 {
		t.Errorf("empty list: %v %v", ps, err)
	}
}

func TestParseBad(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"not list", "a: b", "must be a list"},
		{"not mapping", "- foo", "must be a mapping"},
		{"no widget", "- { title: x }", "missing required key widget"},
		{"widget type", "- { widget: [a] }", "must be a string"},
		{"unknown widget", "- { widget: nope }", `unknown widget "nope"`},
		{"unknown key", "- { widget: tps, bogus: 1 }", `unknown key "bogus"`},
		{"key of other widget", "- { widget: tps, url: http://x }", `unknown key "url"`},
		{"bad size", "- { widget: tps, size: huge }", "size"},
		{"bad id", "- { widget: tps, id: 'a b' }", "id"},
		{"dup id", "- { widget: tps, id: a }\n- { widget: logs, id: a }", `duplicate id "a"`},
		{"default id collides", "- { widget: tps, id: logs-1 }\n- { widget: logs }", `duplicate id "logs-1"`},
		{"dup key", "- { widget: tps, title: a, title: b }", "duplicate key"},
		{"title type", "- { widget: tps, title: [a] }", "title"},
		{"alias", "- &a { widget: tps }\n- *a", "aliases"},
		{"action-panel missing", "- { widget: action-panel }", "missing required key actions"},
		{"action-panel empty", "- { widget: action-panel, actions: [] }", "must not be empty"},
		{"action-panel type", "- { widget: action-panel, actions: x }", "list of strings"},
		{"action-panel entry", "- { widget: action-panel, actions: [1] }", "non-empty strings"},
		{"form no action", "- { widget: form }", "missing required key action"},
		{"form render", "- { widget: form, action: a, render: pdf }", "render"},
		{"markdown no text", "- { widget: markdown }", "missing required key text"},
		{"link no url", "- { widget: link }", "missing required key url"},
		{"link ftp", "- { widget: link, url: 'ftp://x/y' }", "http or https"},
		{"link js", "- { widget: link, url: 'javascript:alert(1)' }", "http or https"},
		{"link relative", "- { widget: embed, url: /foo }", "http or https"},
		{"link creds", "- { widget: link, url: 'http://u:p@x.com' }", "credentials"},
		{"link space", "- { widget: link, url: 'http://x.com/a b' }", "spaces"},
		{"link nohost", "- { widget: link, url: 'http://' }", "host"},
		{"custom no src", "- { widget: custom }", "missing required key src"},
		{"custom dotdot", "- { widget: custom, src: ../x.html }", `".."`},
		{"custom dotdot mid", "- { widget: custom, src: a/../../x.html }", `".."`},
		{"custom abs", "- { widget: custom, src: /etc/passwd }", "relative"},
		{"custom backslash", "- { widget: custom, src: 'a\\b.html' }", "backslashes"},
		{"custom scheme", "- { widget: custom, src: 'https://x/a.html' }", "scheme"},
		{"custom drive", "- { widget: custom, src: 'C:/a.html' }", "scheme"},
		{"custom unclean", "- { widget: custom, src: 'a//b.html' }", "clean"},
		{"custom dot", "- { widget: custom, src: . }", "clean"},
		{"custom ctrl", "- { widget: custom, src: \"a\\x01\" }", "control"},
		{"custom perm", "- { widget: custom, src: a.html, permissions: [root] }", "unknown permission"},
		{"custom perm dup", "- { widget: custom, src: a.html, permissions: [logs, logs] }", "duplicate permission"},
		{"value no source", "- { widget: value }", "missing required key source"},
		{"value both sources", "- { widget: value, source: { http: { path: /a }, exec: { argv: [x] } } }", "exactly one"},
		{"value bad source key", "- { widget: value, source: { ftp: {} } }", `unknown key "ftp"`},
		{"value http no path", "- { widget: value, source: { http: {} } }", "path"},
		{"value http abs url", "- { widget: value, source: { http: { path: 'http://evil/x' } } }", "path"},
		{"value http //", "- { widget: value, source: { http: { path: '//evil/x' } } }", "path"},
		{"value http method", "- { widget: value, source: { http: { path: /a, method: DELETE } } }", "GET or POST"},
		{"value exec empty", "- { widget: value, source: { exec: { argv: [] } } }", "must not be empty"},
		{"value exec no argv", "- { widget: value, source: { exec: {} } }", "argv"},
		{"value both extract", "- { widget: value, source: { http: { path: /a } }, extract: { path: '$', regex: '(a)' } }", "exactly one"},
		{"value bad jsonpath", "- { widget: value, source: { http: { path: /a } }, extract: { path: 'x.y' } }", `start with "$"`},
		{"value bad regex", "- { widget: value, source: { http: { path: /a } }, extract: { regex: '(' } }", "regex"},
		{"value regex groups", "- { widget: value, source: { http: { path: /a } }, extract: { regex: 'a(b)(c)' } }", "one capture group"},
		{"value regex no group", "- { widget: value, source: { http: { path: /a } }, extract: { regex: 'ab' } }", "one capture group"},
		{"value render", "- { widget: value, source: { http: { path: /a } }, render: pie }", "render"},
		{"value interval small", "- { widget: value, source: { http: { path: /a } }, interval: 500ms }", "between"},
		{"value interval bad", "- { widget: value, source: { http: { path: /a } }, interval: soon }", "interval"},
		{"value interval num", "- { widget: value, source: { http: { path: /a } }, interval: 5 }", "interval"},
		{"value min str", "- { widget: value, source: { http: { path: /a } }, min: low }", "min"},
		{"value min>=max", "- { widget: value, source: { http: { path: /a } }, min: 5, max: 5 }", "greater than min"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ps, err := parse(t, tc.src)
			if err == nil {
				t.Fatalf("expected error, got %+v", ps)
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("not a ParseError: %T", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q lacks %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Errorf("error %q lacks a line number", err)
			}
		})
	}
}

func TestParseLineNumbersAndAllProblems(t *testing.T) {
	src := "- { widget: tps }\n- { widget: nope }\n- widget: link\n  url: ftp://x\n  bogus: 1\n"
	_, err := parse(t, src)
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("got %v", err)
	}
	if len(pe.Problems) != 3 {
		t.Fatalf("problems: %q", pe.Problems)
	}
	for i, want := range []string{"line 2:", "line 5:", "line 4:"} {
		if !strings.HasPrefix(pe.Problems[i], want) {
			t.Errorf("problem %d = %q, want prefix %q", i, pe.Problems[i], want)
		}
	}
}

func TestParseTooMany(t *testing.T) {
	src := strings.Repeat("- { widget: tps }\n", maxPanels+1)
	if _, err := parse(t, src); err == nil {
		t.Error("expected error")
	}
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		sb.WriteString("- { widget: nope }\n")
	}
	_, err := parse(t, sb.String())
	var pe *ParseError
	if !errors.As(err, &pe) || len(pe.Problems) > maxProblems+1 {
		t.Errorf("problems not capped: %v", err)
	}
}

func TestApply(t *testing.T) {
	ps := []Panel{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	ids := func(vs []View) string {
		var s []string
		for _, v := range vs {
			s = append(s, v.ID)
		}
		return strings.Join(s, ",")
	}
	tests := []struct {
		name string
		o    Overlay
		want string
	}{
		{"empty", Overlay{}, "a,b,c,d"},
		{"reorder", Overlay{Order: []string{"c", "a"}}, "c,a,b,d"},
		{"unknown ignored", Overlay{Order: []string{"zz", "d", "nope"}}, "d,a,b,c"},
		{"dup in order", Overlay{Order: []string{"b", "b", "a"}}, "b,a,c,d"},
		{"full", Overlay{Order: []string{"d", "c", "b", "a"}}, "d,c,b,a"},
	}
	for _, tc := range tests {
		if got := ids(Apply(ps, tc.o)); got != tc.want {
			t.Errorf("%s: %s want %s", tc.name, got, tc.want)
		}
	}
	vs := Apply(ps, Overlay{Hidden: []string{"b", "x"}, Pinned: []string{"c"}})
	if !vs[1].Hidden || vs[1].Pinned || vs[2].Hidden || !vs[2].Pinned || vs[0].Hidden {
		t.Errorf("flags: %+v", vs)
	}
	if got := Apply(nil, Overlay{Order: []string{"a"}}); len(got) != 0 {
		t.Errorf("nil: %v", got)
	}
}

var testDoc = func() any {
	var d any
	_ = json.Unmarshal([]byte(`{
	  "queue_running": [1,2,3], "name": "héllo", "n": 4.5, "nil": null, "o": {"length": 9, "a b": 1, "q\"": 2},
	  "items": [{"id": 1}, {"id": 2}, {"x": 3}], "empty": []
	}`), &d)
	return d
}()

func TestJSONPath(t *testing.T) {
	tests := []struct {
		path string
		want any
		ok   bool
	}{
		{"$", testDoc, true},
		{"$.n", 4.5, true},
		{"$.queue_running.length", 3.0, true},
		{"$.name.length", 5.0, true},
		{"$.o.length", 9.0, true}, // real key wins
		{"$.items.length", 3.0, true},
		{"$.empty.length", 0.0, true},
		{"$.queue_running[0]", 1.0, true},
		{"$.queue_running[-1]", 3.0, true},
		{"$.queue_running[-3]", 1.0, true},
		{"$.queue_running[-4]", nil, false},
		{"$.queue_running[3]", nil, false},
		{"$.queue_running[99999999999999999999]", nil, false},
		{`$["name"]`, "héllo", true},
		{`$['name']`, "héllo", true},
		{`$.o["a b"]`, 1.0, true},
		{`$.o["q\""]`, 2.0, true},
		{`$.o["length"]`, 9.0, true},
		{`$.name["length"]`, nil, false},
		{"$.nil", nil, true},
		{"$.missing", nil, false},
		{"$.missing.deeper[0]", nil, false},
		{"$.n.x", nil, false},
		{"$.n[0]", nil, false},
		{"$.queue_running[*]", []any{1.0, 2.0, 3.0}, true},
		{"$.items[*].id", []any{1.0, 2.0}, true},
		{"$.items[*].id.length", []any{}, true},
		{"$.empty[*]", []any{}, true},
		{"$.n[*]", []any{}, true},
		{"$.missing[*].x", nil, false},
		{"$.o[*]", []any{1.0, 9.0, 2.0}, true},
		{"$.items[*][*]", []any{1.0, 2.0, 3.0}, true},
		// syntax errors
		{"", nil, false}, {"x", nil, false}, {"$.", nil, false}, {"$..a", nil, false},
		{"$[", nil, false}, {"$[]", nil, false}, {"$[a]", nil, false}, {"$[1", nil, false},
		{"$[-]", nil, false}, {"$[+1]", nil, false}, {"$[*", nil, false}, {"$[*x]", nil, false},
		{`$["a`, nil, false}, {`$["a"`, nil, false}, {`$["a\q"]`, nil, false}, {`$["a\`, nil, false},
		{"$a", nil, false}, {"$]", nil, false}, {"$[1]x", nil, false},
		{"$" + strings.Repeat(".a", maxPathSteps+1), nil, false},
		{"$" + strings.Repeat("a", maxPathLen), nil, false},
	}
	for _, tc := range tests {
		got, ok, err := JSONPath(testDoc, tc.path)
		syntax := ValidatePath(tc.path) != nil
		if syntax {
			if err == nil || ok {
				t.Errorf("%q: want syntax error, got %v %v %v", tc.path, got, ok, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.path, err)
			continue
		}
		if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: got %v,%v want %v,%v", tc.path, got, ok, tc.want, tc.ok)
		}
	}
}

func TestJSONPathSyntaxErrorsListed(t *testing.T) {
	for _, p := range []string{"", "x", "$.", "$..a", "$[", "$[]", "$[a]", `$["a`, "$[*", "$[1]x"} {
		if ValidatePath(p) == nil {
			t.Errorf("%q should be invalid", p)
		}
	}
	for _, p := range []string{"$", "$.a", "$[0]", "$[-1]", "$[*]", `$["a"]`, "$.a.length"} {
		if err := ValidatePath(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}

func TestJSONPathBlowup(t *testing.T) {
	arr := make([]any, 200)
	for i := range arr {
		arr[i] = make([]any, 200)
		for j := range arr[i].([]any) {
			arr[i].([]any)[j] = float64(j)
		}
	}
	// 200 * 200 * ... would explode; the cap must turn it into an error.
	doc := []any{arr, arr, arr}
	_, _, err := JSONPath(doc, "$[*][*][*][*]")
	if err == nil {
		t.Error("expected result cap error")
	}
}

func TestExtract(t *testing.T) {
	tests := []struct {
		name, raw, path, re string
		want                any
		err                 bool
	}{
		{"path num", `{"a":{"b":[7]}}`, "$.a.b[0]", "", 7.0, false},
		{"path len", `{"q":[1,2]}`, "$.q.length", "", 2.0, false},
		{"path str", `{"s":"x"}`, "$.s", "", "x", false},
		{"path missing", `{}`, "$.s", "", nil, true},
		{"path not json", `nope`, "$.s", "", nil, true},
		{"path bad syntax", `{}`, "s", "", nil, true},
		{"regex num", "temp: 61\n", "", `(\d+)`, 61.0, false},
		{"regex float", "x=-1.5e1", "", `x=(\S+)`, -15.0, false},
		{"regex str", "name: foo ", "", `name: (\w+)`, "foo", false},
		{"regex nomatch", "abc", "", `(\d+)`, nil, true},
		{"regex nogroup", "abc", "", `\d+`, nil, true},
		{"regex bad", "abc", "", `(`, nil, true},
		{"regex nan", "NaN", "", `(\w+)`, "NaN", false},
		{"both", `{}`, "$", `(a)`, nil, true},
		{"neither", "  hi \n", "", "", "hi", false},
	}
	for _, tc := range tests {
		got, err := Extract([]byte(tc.raw), tc.path, tc.re)
		if (err != nil) != tc.err {
			t.Errorf("%s: err %v", tc.name, err)
			continue
		}
		if !tc.err && !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %#v want %#v", tc.name, got, tc.want)
		}
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewStore(db)
}

func TestOverlayStore(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	o, err := s.Overlay(ctx, "i1")
	if err != nil || len(o.Order)+len(o.Hidden)+len(o.Pinned) != 0 {
		t.Fatalf("empty: %v %v", o, err)
	}
	want := Overlay{Order: []string{"b", "a"}, Hidden: []string{"c"}, Pinned: []string{"a"}}
	if err := s.SetOverlay(ctx, "i1", Overlay{Order: []string{"b", "a", "b", ""}, Hidden: []string{"c"}, Pinned: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOverlay(ctx, "i2", Overlay{Hidden: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOverlay(ctx, "i3", Overlay{Pinned: []string{"p", "q"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Overlay(ctx, "i1")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v %v", got, err)
	}
	pins, err := s.Pinned(ctx)
	if err != nil || !reflect.DeepEqual(pins, map[string][]string{"i1": {"a"}, "i3": {"p", "q"}}) {
		t.Fatalf("pins %v %v", pins, err)
	}
	if err := s.SetOverlay(ctx, "i1", Overlay{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Overlay(ctx, "i1"); len(got.Order) != 0 {
		t.Errorf("not cleared: %+v", got)
	}
	big := make([]string, maxOverlayIDs+1)
	for i := range big {
		big[i] = strings.Repeat("x", 5) + string(rune('a'+i%26)) + strings.Repeat("y", i/26+1)
	}
	var le *LimitError
	if err := s.SetOverlay(ctx, "i1", Overlay{Order: big}); !errors.As(err, &le) {
		t.Errorf("want LimitError, got %v", err)
	}
	if err := s.SetOverlay(ctx, "i1", Overlay{Order: []string{strings.Repeat("z", 200)}}); !errors.As(err, &le) {
		t.Errorf("want LimitError, got %v", err)
	}
}

func TestKV(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, ok, err := s.KVGet(ctx, "i", "p", "k"); ok || err != nil {
		t.Fatalf("missing: %v %v", ok, err)
	}
	for _, v := range []string{"one", "two"} {
		if err := s.KVSet(ctx, "i", "p", "k", v); err != nil {
			t.Fatal(err)
		}
	}
	if v, ok, _ := s.KVGet(ctx, "i", "p", "k"); !ok || v != "two" {
		t.Errorf("got %q %v", v, ok)
	}
	_ = s.KVSet(ctx, "i", "p", "j", "x")
	_ = s.KVSet(ctx, "i", "other", "k", "o")
	_ = s.KVSet(ctx, "i2", "p", "k", "o2")
	m, err := s.KVList(ctx, "i", "p")
	if err != nil || !reflect.DeepEqual(m, map[string]string{"k": "two", "j": "x"}) {
		t.Errorf("list %v %v", m, err)
	}
	if err := s.KVSet(ctx, "i", "p", "j", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.KVGet(ctx, "i", "p", "j"); ok {
		t.Error("not deleted")
	}
	if err := s.KVSet(ctx, "i", "p", "never", ""); err != nil {
		t.Errorf("delete missing: %v", err)
	}
	if m, _ := s.KVList(ctx, "nobody", "p"); m == nil || len(m) != 0 {
		t.Errorf("empty list should be empty map: %v", m)
	}
}

func TestKVLimits(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	var le *LimitError
	if err := s.KVSet(ctx, "i", "p", "", "v"); !errors.As(err, &le) {
		t.Errorf("empty key: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", strings.Repeat("k", MaxKeyBytes+1), "v"); !errors.As(err, &le) {
		t.Errorf("long key: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", strings.Repeat("k", MaxKeyBytes), "v"); err != nil {
		t.Errorf("max key: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", "bad\xff", "v"); !errors.As(err, &le) || !utf8.ValidString("") {
		t.Errorf("invalid utf8 key: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", "big", strings.Repeat("v", MaxValueBytes+1)); !errors.As(err, &le) {
		t.Errorf("big value: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", "big", strings.Repeat("v", MaxValueBytes)); err != nil {
		t.Errorf("max value: %v", err)
	}
	// Fill to the cap (the keys above already hold 2).
	m, _ := s.KVList(ctx, "i", "p")
	for i := len(m); i < MaxKeysPerPane; i++ {
		if err := s.KVSet(ctx, "i", "p", "key"+strings.Repeat("0", 3)+string(rune('A'+i/26))+string(rune('a'+i%26)), "v"); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
	if err := s.KVSet(ctx, "i", "p", "onemore", "v"); !errors.As(err, &le) || le.What != "keys" {
		t.Errorf("257th key: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", "big", "updated"); err != nil {
		t.Errorf("update at cap: %v", err)
	}
	if err := s.KVSet(ctx, "i", "other", "onemore", "v"); err != nil {
		t.Errorf("other panel: %v", err)
	}
	if err := s.KVSet(ctx, "i", "p", "big", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.KVSet(ctx, "i", "p", "onemore", "v"); err != nil {
		t.Errorf("after delete: %v", err)
	}
}

func TestDeleteInstall(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	_ = s.SetOverlay(ctx, "a", Overlay{Pinned: []string{"x"}})
	_ = s.SetOverlay(ctx, "b", Overlay{Pinned: []string{"y"}})
	_ = s.KVSet(ctx, "a", "p", "k", "v")
	_ = s.KVSet(ctx, "b", "p", "k", "v")
	if err := s.DeleteInstall(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.KVList(ctx, "a", "p"); len(m) != 0 {
		t.Errorf("kv left: %v", m)
	}
	if m, _ := s.KVList(ctx, "b", "p"); len(m) != 1 {
		t.Errorf("b kv: %v", m)
	}
	pins, _ := s.Pinned(ctx)
	if !reflect.DeepEqual(pins, map[string][]string{"b": {"y"}}) {
		t.Errorf("pins %v", pins)
	}
}

func FuzzJSONPath(f *testing.F) {
	for _, s := range []string{"$", "$.a.b", "$[0]", "$[-1]", "$[*]", `$["a"]`, "$.a.length", "$[*][*][*]", `$['\`, "", "$[99999999999999999999]", "$.é[*]"} {
		f.Add(s)
	}
	doc := map[string]any{"a": []any{map[string]any{"b": 1.0}, "s", []any{1.0, 2.0}}, "length": 2.0}
	f.Fuzz(func(t *testing.T, path string) {
		v, ok, err := JSONPath(doc, path)
		if err != nil && (ok || v != nil) {
			t.Fatalf("error with result: %v %v", v, ok)
		}
		if (ValidatePath(path) != nil) != (err != nil && ValidatePath(path) != nil) {
			t.Fatalf("inconsistent validation for %q", path)
		}
	})
}

func FuzzExtract(f *testing.F) {
	f.Add([]byte(`{"a":[1]}`), "$.a[0]", "")
	f.Add([]byte("x 12"), "", `(\d+)`)
	f.Fuzz(func(t *testing.T, raw []byte, path, re string) {
		_, _ = Extract(raw, path, re)
	})
}

func FuzzParse(f *testing.F) {
	f.Add("- { widget: tps }")
	f.Add("- { widget: custom, src: a/b.html, permissions: [actions] }")
	f.Add("- { widget: value, source: { http: { path: /q } }, extract: { path: '$.a' }, interval: 2s, min: 1, max: 2 }")
	f.Add("- &a { widget: tps }\n- *a")
	f.Add("[[[[")
	f.Fuzz(func(t *testing.T, src string) {
		var n yaml.Node
		if yaml.Unmarshal([]byte(src), &n) != nil {
			return
		}
		ps, err := Parse(n)
		if err != nil && ps != nil {
			t.Fatal("result with error")
		}
		for _, p := range ps {
			if p.ID == "" || p.Widget == "" {
				t.Fatalf("bad panel %+v", p)
			}
		}
	})
}

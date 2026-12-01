package params

import (
	"os"
	"strings"
	"testing"
)

const catalogPath = "../catalog/builtin/params/llama-server.yaml"
const helpPath = "testdata/llama-server-help.txt"

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

func fp(f float64) *float64 { return &f }

func TestParseCatalogStrict(t *testing.T) {
	good := "engine: x\nparams:\n  - {key: a, aliases: [b], label: A, type: int}\n"
	if _, err := ParseCatalog([]byte(good)); err != nil {
		t.Fatalf("good catalog: %v", err)
	}
	cases := map[string]string{
		"empty":          "",
		"unknown field":  "engine: x\nparams:\n  - {key: a, label: A, type: int, bogus: 1}\n",
		"unknown top":    "engine: x\nwat: 1\nparams: []\n",
		"dup key":        "engine: x\nparams:\n  - {key: a, label: A, type: int}\n  - {key: a, label: B, type: int}\n",
		"dup alias":      "engine: x\nparams:\n  - {key: a, aliases: [z], label: A, type: int}\n  - {key: b, aliases: [z], label: B, type: int}\n",
		"alias eq key":   "engine: x\nparams:\n  - {key: a, label: A, type: int}\n  - {key: b, aliases: [a], label: B, type: int}\n",
		"bad type":       "engine: x\nparams:\n  - {key: a, label: A, type: number}\n",
		"empty key":      "engine: x\nparams:\n  - {key: '', label: A, type: int}\n",
		"dashed key":     "engine: x\nparams:\n  - {key: --a, label: A, type: int}\n",
		"missing label":  "engine: x\nparams:\n  - {key: a, type: int}\n",
		"choice no opts": "engine: x\nparams:\n  - {key: a, label: A, type: choice}\n",
		"options non-ch": "engine: x\nparams:\n  - {key: a, label: A, type: int, options: [{value: x}]}\n",
		"min>max":        "engine: x\nparams:\n  - {key: a, label: A, type: int, min: 5, max: 1}\n",
		"bad default":    "engine: x\nparams:\n  - {key: a, label: A, type: int, default: abc}\n",
		"default range":  "engine: x\nparams:\n  - {key: a, label: A, type: int, min: 1, default: 0}\n",
		"malformed yaml": "engine: [\n",
	}
	for name, doc := range cases {
		if _, err := ParseCatalog([]byte(doc)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestLookupCanonical(t *testing.T) {
	c, err := ParseCatalog([]byte("engine: x\nparams:\n  - {key: ctx-size, aliases: [c], label: C, type: int}\n  - {key: temp, aliases: [temperature], label: T, type: float}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"c": "ctx-size", "ctx-size": "ctx-size", "temperature": "temp", "mystery": "mystery", "": ""} {
		if got := c.Canonical(in); got != want {
			t.Errorf("Canonical(%q)=%q want %q", in, got, want)
		}
	}
	if p, ok := c.Lookup("c"); !ok || p.Key != "ctx-size" {
		t.Errorf("Lookup(c)=%v,%v", p, ok)
	}
	if _, ok := c.Lookup("nope"); ok {
		t.Error("Lookup(nope) should miss")
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		p    Param
		in   any
		want any
		bad  bool
	}{
		{"int string", Param{Key: "k", Type: TypeInt}, " 42 ", 42, false},
		{"int float whole", Param{Key: "k", Type: TypeInt}, 8.0, 8, false},
		{"int float frac", Param{Key: "k", Type: TypeInt}, 8.5, nil, true},
		{"int junk", Param{Key: "k", Type: TypeInt}, "x", nil, true},
		{"int string frac", Param{Key: "k", Type: TypeInt}, "1.5", nil, true},
		{"int below", Param{Key: "k", Type: TypeInt, Min: fp(1)}, 0, nil, true},
		{"int above", Param{Key: "k", Type: TypeInt, Max: fp(10)}, "11", nil, true},
		{"int edge", Param{Key: "k", Type: TypeInt, Min: fp(1), Max: fp(10)}, int64(10), 10, false},
		{"int bool", Param{Key: "k", Type: TypeInt}, true, nil, true},
		{"float string", Param{Key: "k", Type: TypeFloat}, "0.75", 0.75, false},
		{"float int", Param{Key: "k", Type: TypeFloat}, 2, 2.0, false},
		{"float nan", Param{Key: "k", Type: TypeFloat}, "NaN", nil, true},
		{"float range", Param{Key: "k", Type: TypeFloat, Min: fp(0), Max: fp(1)}, "1.5", nil, true},
		{"bool true", Param{Key: "k", Type: TypeBool}, "ON", true, false},
		{"bool 0", Param{Key: "k", Type: TypeBool}, "0", false, false},
		{"bool native", Param{Key: "k", Type: TypeBool}, true, true, false},
		{"bool int", Param{Key: "k", Type: TypeBool}, 1, true, false},
		{"bool junk", Param{Key: "k", Type: TypeBool}, "maybe", nil, true},
		{"string", Param{Key: "k", Type: TypeString}, "a b", "a b", false},
		{"string number", Param{Key: "k", Type: TypeString}, 5, "5", false},
		{"string nul", Param{Key: "k", Type: TypeString}, "a\x00b", nil, true},
		{"string slice", Param{Key: "k", Type: TypeString}, []int{1}, nil, true},
		{"path", Param{Key: "k", Type: TypePath}, "/tmp/m.gguf", "/tmp/m.gguf", false},
		{"choice ok", Param{Key: "k", Type: TypeChoice, Options: []Option{{Value: "a"}, {Value: "b"}}}, " b", "b", false},
		{"choice bad", Param{Key: "k", Type: TypeChoice, Options: []Option{{Value: "a"}}}, "z", nil, true},
		{"unknown type", Param{Key: "k", Type: "weird"}, "x", nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.p.Validate(tc.in)
			if (err != nil) != tc.bad {
				t.Fatalf("err=%v bad=%v", err, tc.bad)
			}
			if !tc.bad && got != tc.want {
				t.Fatalf("got %#v (%T) want %#v", got, got, tc.want)
			}
		})
	}
}

func TestParseHelpSynthetic(t *testing.T) {
	help := `----- common params -----

-h,    --help, --usage                  print usage and exit
-c,    --ctx-size N                     size of the prompt context (default: 4096)
                                        (env: LLAMA_ARG_CTX_SIZE)
--temp, --temperature N                 temperature (default: 0.80)
-fa,   --flash-attn [on|off|auto]       use flash attention (default: 'auto')
-sm,   --split-mode {none,layer,row}    how to split
-kvo,  --kv-offload, -nkvo, --no-kv-offload
                                        whether to offload (default: enabled)
--no-host                               bypass host buffer
-m,    --model FNAME                    model path to load
-ot,   --override-tensor <tensor name pattern>=<buffer type>,...
                                        override tensor buffer type
--poll <0...100>                        polling level (default: 50)
--cpu-strict <0|1>                      strict (default: 0)
--draft-max N                           the argument has been removed. use something else
-ctk,  --cache-type-k TYPE              KV type
                                        allowed values: f32, f16, q8_0
                                        (default: f16)
`
	got := ParseHelp(help)
	byKey := map[string]Param{}
	for _, p := range got {
		byKey[p.Key] = p
		if !p.Discovered || p.Group != GroupAdvanced {
			t.Errorf("%s: Discovered=%v Group=%q", p.Key, p.Discovered, p.Group)
		}
	}
	for _, k := range []string{"help", "usage", "draft-max"} {
		if _, ok := byKey[k]; ok {
			t.Errorf("%s should be skipped", k)
		}
	}
	check := func(key, typ string, def any, aliases ...string) Param {
		t.Helper()
		p, ok := byKey[key]
		if !ok {
			t.Fatalf("missing %s", key)
		}
		if p.Type != typ {
			t.Errorf("%s: type %s want %s", key, p.Type, typ)
		}
		if p.Default != def {
			t.Errorf("%s: default %#v want %#v", key, p.Default, def)
		}
		if strings.Join(p.Aliases, ",") != strings.Join(aliases, ",") {
			t.Errorf("%s: aliases %v want %v", key, p.Aliases, aliases)
		}
		return p
	}
	check("ctx-size", TypeInt, 4096, "c")
	check("temp", TypeFloat, 0.8, "temperature")
	if p := check("flash-attn", TypeChoice, "auto", "fa"); len(p.Options) != 3 {
		t.Errorf("flash-attn options: %v", p.Options)
	}
	check("split-mode", TypeChoice, nil, "sm")
	check("kv-offload", TypeBool, true, "kvo") // negations are not aliases
	check("no-host", TypeBool, nil)
	check("model", TypePath, nil, "m")
	check("override-tensor", TypeString, nil, "ot")
	if p := check("poll", TypeInt, 50); p.Min == nil || *p.Max != 100 {
		t.Errorf("poll range: %+v", p)
	}
	if p := check("cpu-strict", TypeInt, 0); *p.Max != 1 {
		t.Errorf("cpu-strict max")
	}
	if p := check("cache-type-k", TypeChoice, "f16", "ctk"); len(p.Options) != 3 || strings.Contains(p.Help, "env:") {
		t.Errorf("cache-type-k: %+v", p)
	}
}

func TestParseHelpFixture(t *testing.T) {
	got := ParseHelp(string(readFile(t, helpPath)))
	if len(got) < 200 {
		t.Fatalf("only %d params from fixture", len(got))
	}
	byName := map[string]Param{}
	names := map[string]string{}
	for _, p := range got {
		if byName[p.Key].Key != "" {
			t.Errorf("duplicate key %s", p.Key)
		}
		byName[p.Key] = p
		for _, n := range append([]string{p.Key}, p.Aliases...) {
			if owner, dup := names[n]; dup {
				t.Errorf("name %q used by %s and %s", n, owner, p.Key)
			}
			names[n] = p.Key
		}
	}
	for alias, key := range map[string]string{
		"c": "ctx-size", "ngl": "gpu-layers", "t": "threads", "fa": "flash-attn",
		"ctk": "cache-type-k", "ub": "ubatch-size", "np": "parallel", "md": "spec-draft-model",
		"temperature": "temp", "ncmoe": "n-cpu-moe", "ot": "override-tensor",
	} {
		if names[alias] != key {
			t.Errorf("alias %q -> %q, want %q", alias, names[alias], key)
		}
	}
	for _, skip := range []string{"help", "version", "list-devices", "draft", "draft-min", "spec-ngram-size-n"} {
		if _, ok := names[skip]; ok {
			t.Errorf("%s should be skipped", skip)
		}
	}
	for _, neg := range []string{"no-perf", "nkvo", "no-kv-offload", "nr", "no-jinja", "nocb"} {
		if _, ok := names[neg]; ok {
			t.Errorf("negation %q must not be a name", neg)
		}
	}
	if p := byName["ctx-size"]; p.Type != TypeInt || p.Default != 0 {
		t.Errorf("ctx-size: %+v", p)
	}
	if p := byName["jinja"]; p.Type != TypeBool || p.Default != true {
		t.Errorf("jinja: %+v", p)
	}
	if p := byName["cache-type-v"]; p.Type != TypeChoice || len(p.Options) < 5 {
		t.Errorf("cache-type-v: %+v", p)
	}
	if p := byName["top-p"]; p.Type != TypeFloat || p.Default != 0.95 {
		t.Errorf("top-p: %+v", p)
	}
}

func TestMerge(t *testing.T) {
	cur, err := ParseCatalog([]byte("engine: x\nparams:\n  - {key: ctx-size, aliases: [c], label: C, type: int, group: Context}\n  - {key: n-gpu-layers, aliases: [ngl, gpu-layers], label: G, type: string}\n"))
	if err != nil {
		t.Fatal(err)
	}
	disc := []Param{
		{Key: "ctx-size", Aliases: []string{"c"}, Type: TypeInt},
		{Key: "gpu-layers", Aliases: []string{"n-gpu-layers", "ngl"}, Type: TypeString}, // matched via alias overlap
		{Key: "ctx", Aliases: []string{"c"}, Type: TypeInt},                             // alias collides
		{Key: "brand-new", Aliases: []string{"bn"}, Type: TypeBool},
		{Key: "brand-new", Type: TypeBool}, // duplicate within discovered
	}
	m := Merge(cur, disc)
	if m.Engine != "x" || len(m.Params) != 3 {
		t.Fatalf("merged: %+v", m)
	}
	if len(cur.Params) != 2 {
		t.Error("Merge modified its input")
	}
	last := m.Params[2]
	if last.Key != "brand-new" || last.Group != GroupAdvanced || !last.Discovered {
		t.Errorf("discovered param: %+v", last)
	}
	if m.Params[0].Discovered {
		t.Error("curated param marked discovered")
	}
	if got := Merge(nil, disc[3:4]); len(got.Params) != 1 {
		t.Errorf("Merge(nil): %+v", got)
	}
}

func TestMergeFixture(t *testing.T) {
	cur, err := ParseCatalog(readFile(t, catalogPath))
	if err != nil {
		t.Fatal(err)
	}
	disc := ParseHelp(string(readFile(t, helpPath)))
	m := Merge(cur, disc)
	if len(m.Params) <= len(cur.Params) {
		t.Fatalf("merge added nothing: %d <= %d", len(m.Params), len(cur.Params))
	}
	seen := map[string]bool{}
	for i, p := range m.Params {
		for _, n := range append([]string{p.Key}, p.Aliases...) {
			if seen[n] {
				t.Errorf("name %q appears twice after merge (param %s)", n, p.Key)
			}
			seen[n] = true
		}
		if i < len(cur.Params) && p.Discovered {
			t.Errorf("curated %s marked discovered", p.Key)
		}
		if i >= len(cur.Params) && (!p.Discovered || p.Group != GroupAdvanced) {
			t.Errorf("discovered %s: %+v", p.Key, p)
		}
	}
	// A curated flag must not reappear as discovered under its other spelling.
	if _, ok := m.Lookup("gpu-layers"); !ok || m.Canonical("gpu-layers") != "n-gpu-layers" {
		t.Error("gpu-layers should resolve to n-gpu-layers")
	}
	// Something the curated file leaves out is picked up.
	if p, ok := m.Lookup("tts-voice"); !ok || !p.Discovered {
		t.Errorf("tts-voice not discovered: %+v %v", p, ok)
	}
}

// TestCuratedCatalogMatchesHelp keeps the shipped catalog honest: every key and
// alias must be a real spelling of the same option in the captured --help, and
// the data must be self-consistent.
func TestCuratedCatalogMatchesHelp(t *testing.T) {
	cur, err := ParseCatalog(readFile(t, catalogPath))
	if err != nil {
		t.Fatal(err)
	}
	if cur.Engine != "llama-server" {
		t.Errorf("engine=%q", cur.Engine)
	}
	entryOf := map[string]int{}
	for i, e := range parseEntries(string(readFile(t, helpPath))) {
		for _, n := range e.names {
			entryOf[n] = i
		}
	}
	basic := 0
	for _, p := range cur.Params {
		idx, ok := entryOf[p.Key]
		if !ok {
			t.Errorf("key %q not in --help", p.Key)
			continue
		}
		for _, a := range p.Aliases {
			if j, ok := entryOf[a]; !ok || j != idx {
				t.Errorf("alias %q of %q not an alternate spelling in --help", a, p.Key)
			}
		}
		if p.Basic {
			basic++
		}
		if p.Group == "" || p.Help == "" {
			t.Errorf("%s: missing group or help", p.Key)
		}
		if p.Type == TypeChoice {
			for _, o := range p.Options {
				if o.Value == "" {
					t.Errorf("%s: empty option value", p.Key)
				}
			}
		}
	}
	if basic < 6 || basic > 10 {
		t.Errorf("%d basic params, want about 8", basic)
	}
	model, ok := cur.Lookup("m")
	if !ok || model.Key != "model" || model.Basic || model.Type != TypePath {
		t.Errorf("model param: %+v", model)
	}
	for alias, key := range map[string]string{"c": "ctx-size", "ngl": "n-gpu-layers", "t": "threads", "fa": "flash-attn",
		"ctk": "cache-type-k", "ctv": "cache-type-v", "b": "batch-size", "ub": "ubatch-size", "np": "parallel", "md": "model-draft", "temperature": "temp"} {
		if cur.Canonical(alias) != key {
			t.Errorf("Canonical(%q)=%q want %q", alias, cur.Canonical(alias), key)
		}
	}
}

func TestCuratedCatalogChoices(t *testing.T) {
	cur, err := ParseCatalog(readFile(t, catalogPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range cur.Params {
		if p.Type == TypeChoice && p.Default != nil {
			if _, err := p.Validate(p.Default); err != nil {
				t.Errorf("%s default: %v", p.Key, err)
			}
		}
	}
	fa, _ := cur.Lookup("fa")
	for _, v := range []string{"on", "off", "auto"} {
		if _, err := fa.Validate(v); err != nil {
			t.Errorf("flash-attn %s: %v", v, err)
		}
	}
	if _, err := fa.Validate("sometimes"); err == nil {
		t.Error("flash-attn accepted junk")
	}
}

package recipe

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/expr"
)

func nvidiaLinux() expr.Env {
	return expr.Env{
		"os": "linux", "arch": "amd64",
		"cpu": map[string]any{"threads": 16, "cores": 8},
		"gpus": []any{map[string]any{"index": 0, "vendor": "nvidia", "name": "RTX 4090",
			"vram": uint64(24 << 30), "cuda_arch": "89"}},
		"sdk":   map[string]any{"cuda": "12.8", "vulkan": ""},
		"tools": map[string]any{"cmake": "/usr/bin/cmake", "cxx": "/usr/bin/c++", "nvcc": "/usr/local/cuda/bin/nvcc", "git": "/usr/bin/git"},
	}
}

func macM2() expr.Env {
	return expr.Env{
		"os": "darwin", "arch": "arm64",
		"cpu": map[string]any{"threads": 12, "cores": 12},
		"gpus": []any{map[string]any{"index": 0, "vendor": "apple", "name": "Apple M2 Pro",
			"unified": true, "cuda_arch": ""}},
		"sdk":   map[string]any{"metal": true, "xcode": "/Applications/Xcode.app"},
		"tools": map[string]any{"cmake": "/opt/homebrew/bin/cmake", "cxx": "/usr/bin/c++"},
	}
}

func bareLinux() expr.Env {
	return expr.Env{
		"os": "linux", "arch": "amd64",
		"cpu":   map[string]any{"threads": 4},
		"gpus":  []any{},
		"sdk":   map[string]any{},
		"tools": map[string]any{"git": "/usr/bin/git"},
	}
}

func resolveAndPlan(t *testing.T, r *Recipe, facts expr.Env, given map[string]any) (map[string]any, *Plan) {
	t.Helper()
	vals, _, err := r.ResolveInputs(facts, given)
	if err != nil {
		t.Fatalf("ResolveInputs: %v", err)
	}
	pl, err := r.Plan(facts, vals, "/data/installs/llama.cpp")
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return vals, pl
}

func argvOf(pl *Plan, name string) []string {
	for _, s := range pl.Install {
		if s.Name == name {
			return s.Argv
		}
	}
	return nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestParseLlamaFixture(t *testing.T) {
	r := loadFixture(t, "llama.cpp.yaml")
	if r.ID != "llama.cpp" || r.Kind != "runner" || r.Format != 1 || r.Version != "2026.11.1" {
		t.Fatalf("header: %+v", r)
	}
	var names []string
	for _, in := range r.Inputs {
		names = append(names, in.Name)
	}
	if want := []string{"method", "backend", "devices", "native_cpu", "ref"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("input order %v want %v", names, want)
	}
	if len(r.Inputs[1].Options) != 5 || r.Inputs[1].Options[0].When == "" {
		t.Fatalf("backend options: %+v", r.Inputs[1].Options)
	}
	if !r.Inputs[3].Advanced || r.Inputs[3].Default != true {
		t.Fatalf("native_cpu: %+v", r.Inputs[3])
	}
	cfg := r.Install[0]
	if cfg.Name != "Configure" || len(cfg.Run) != 9 || cfg.Run[4].When == "" || cfg.Run[4].Values[0] != "-DGGML_CUDA=ON" {
		t.Fatalf("configure: %+v", cfg)
	}
	if r.Install[1].Progress == nil || r.Install[1].Progress.Regex != `\[\s*(\d+)%\]` {
		t.Fatalf("progress: %+v", r.Install[1].Progress)
	}
	if r.Update == nil || r.Update.Reuse != "install" || !r.Update.Pull {
		t.Fatalf("update: %+v", r.Update)
	}
	if r.Launch.Params.Style != "gnu" || r.Launch.Params.Rename["model"] != "-m" || r.Launch.ReadyTimeout.Minutes() != 10 || r.Launch.Health.Expect != 200 {
		t.Fatalf("launch: %+v", r.Launch)
	}
	if r.Params == nil || r.Params.Catalog != "params/llama-server.yaml" || len(r.Params.Discover) != 2 {
		t.Fatalf("params: %+v", r.Params)
	}
	if r.Lifecycle.Prefer != "free" || r.Lifecycle.Stop.Signal != "TERM" || r.Lifecycle.Stop.Grace.Seconds() != 10 || r.Lifecycle.Free.IsZero() {
		t.Fatalf("lifecycle: %+v", r.Lifecycle)
	}
	if r.Metrics.IsZero() || r.Panels.IsZero() || !r.Actions.IsZero() {
		t.Fatalf("raw nodes: metrics zero=%v panels zero=%v actions zero=%v", r.Metrics.IsZero(), r.Panels.IsZero(), r.Actions.IsZero())
	}
	if len(r.Hash()) != 64 || r.Hash() != loadFixture(t, "llama.cpp.yaml").Hash() {
		t.Fatalf("hash %q", r.Hash())
	}
}

func TestLlamaCudaBuild(t *testing.T) {
	r := loadFixture(t, "llama.cpp.yaml")
	facts := nvidiaLinux()
	vals, views, err := r.ResolveInputs(facts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if vals["method"] != "build" || vals["backend"] != "cuda" || vals["native_cpu"] != true || vals["ref"] != "master" {
		t.Fatalf("values: %v", vals)
	}
	if devs, _ := vals["devices"].([]any); len(devs) != 1 {
		t.Fatalf("devices: %#v", vals["devices"])
	}
	avail := map[string]bool{}
	for _, o := range views[1].Options {
		avail[o.Value.(string)] = o.Available
	}
	if want := map[string]bool{"cuda": true, "rocm": false, "vulkan": false, "metal": false, "cpu": true}; !reflect.DeepEqual(avail, want) {
		t.Fatalf("availability %v want %v", avail, want)
	}
	if !views[0].Visible || views[0].Value != "build" || views[0].Default != "build" {
		t.Fatalf("view0: %+v", views[0])
	}

	pl, err := r.Plan(facts, vals, "/opt/llama")
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Unmet) != 0 {
		t.Fatalf("unmet: %+v", pl.Unmet)
	}
	if pl.Source == nil || pl.Source.Git == nil || pl.Source.Git.Repo != "https://github.com/ggml-org/llama.cpp" || pl.Source.Git.Ref != "master" {
		t.Fatalf("source: %+v", pl.Source)
	}
	wantCfg := []string{"cmake", "-S .", "-B build", "-DCMAKE_BUILD_TYPE=Release", "-DGGML_CUDA=ON", "-DCMAKE_CUDA_ARCHITECTURES=89"}
	if got := argvOf(pl, "Configure"); !reflect.DeepEqual(got, wantCfg) {
		t.Fatalf("configure argv %q want %q", got, wantCfg)
	}
	wantBuild := []string{"cmake", "--build", "build", "--config", "Release", "-j", "16", "--target", "llama-server"}
	if got := argvOf(pl, "Build"); !reflect.DeepEqual(got, wantBuild) {
		t.Fatalf("build argv %q", got)
	}
	if pl.Install[1].Progress != `\[\s*(\d+)%\]` || pl.Install[0].Dir != "." {
		t.Fatalf("step meta: %+v", pl.Install[1])
	}
	if pl.Binary != "build/bin/llama-server" || !pl.Pull || len(pl.Update) != 2 {
		t.Fatalf("binary/update: %q pull=%v update=%d", pl.Binary, pl.Pull, len(pl.Update))
	}
	if len(pl.Warnings) != 0 {
		t.Fatalf("warnings: %v", pl.Warnings)
	}

	// native_cpu=false adds -DGGML_NATIVE=OFF; two GPUs give a semicolon list.
	facts["gpus"] = []any{
		map[string]any{"index": 0, "vendor": "nvidia", "cuda_arch": "89"},
		map[string]any{"index": 1, "vendor": "nvidia", "cuda_arch": "86"},
	}
	vals, _ = mustResolve(t, r, facts, map[string]any{"native_cpu": false})
	pl, err = r.Plan(facts, vals, "/opt/llama")
	if err != nil {
		t.Fatal(err)
	}
	cfg := argvOf(pl, "Configure")
	if !contains(cfg, "-DGGML_NATIVE=OFF") || !contains(cfg, "-DCMAKE_CUDA_ARCHITECTURES=89;86") {
		t.Fatalf("configure %q", cfg)
	}
	// GPU subset selected by index.
	vals, _ = mustResolve(t, r, facts, map[string]any{"devices": []any{1}})
	pl, _ = r.Plan(facts, vals, "/opt/llama")
	if !contains(argvOf(pl, "Configure"), "-DCMAKE_CUDA_ARCHITECTURES=86") {
		t.Fatalf("subset: %q", argvOf(pl, "Configure"))
	}
}

func mustResolve(t *testing.T, r *Recipe, facts expr.Env, given map[string]any) (map[string]any, []InputView) {
	t.Helper()
	v, views, err := r.ResolveInputs(facts, given)
	if err != nil {
		t.Fatalf("ResolveInputs: %v", err)
	}
	return v, views
}

func TestLlamaMetal(t *testing.T) {
	r := loadFixture(t, "llama.cpp.yaml")
	vals, pl := resolveAndPlan(t, r, macM2(), nil)
	if vals["backend"] != "metal" || vals["method"] != "build" {
		t.Fatalf("values: %v", vals)
	}
	cfg := argvOf(pl, "Configure")
	if contains(cfg, "-DGGML_CUDA=ON") || len(cfg) != 4 {
		t.Fatalf("metal configure: %q", cfg)
	}
	if got := argvOf(pl, "Build"); got[6] != "12" {
		t.Fatalf("build threads: %q", got)
	}
	if len(pl.Unmet) != 0 {
		t.Fatalf("unmet %+v", pl.Unmet)
	}
}

func TestLlamaPrebuiltCPU(t *testing.T) {
	r := loadFixture(t, "llama.cpp.yaml")
	vals, pl := resolveAndPlan(t, r, bareLinux(), nil)
	if vals["method"] != "prebuilt" || vals["backend"] != "cpu" {
		t.Fatalf("values: %v", vals)
	}
	if len(pl.Install) != 0 || len(pl.Unmet) != 0 {
		t.Fatalf("install=%v unmet=%v", pl.Install, pl.Unmet)
	}
	if pl.Source == nil || pl.Source.Release == nil || pl.Source.Release.GitHub != "ggml-org/llama.cpp" || pl.Source.Release.Asset != "*linux*amd64*cpu*" {
		t.Fatalf("source: %+v", pl.Source)
	}
	if pl.Binary != "llama-server" {
		t.Fatalf("binary %q", pl.Binary)
	}
}

func TestLlamaMissingFactsEntirely(t *testing.T) {
	// No gpus/sdk/tools keys at all must still resolve (nil-safe facts).
	r := loadFixture(t, "llama.cpp.yaml")
	vals, _ := mustResolve(t, r, expr.Env{"os": "linux", "arch": "amd64"}, nil)
	if vals["backend"] != "cpu" || vals["method"] != "prebuilt" {
		t.Fatalf("values: %v", vals)
	}
}

func TestLlamaUnmetRequirements(t *testing.T) {
	r := loadFixture(t, "llama.cpp.yaml")
	// Build requested without cmake.
	vals, pl := resolveAndPlan(t, r, bareLinux(), map[string]any{"method": "build"})
	if vals["method"] != "build" || len(pl.Unmet) != 1 || !strings.Contains(pl.Unmet[0].Fix, "Install CMake") {
		t.Fatalf("unmet: %+v", pl.Unmet)
	}
	// CUDA build without nvcc/CUDA SDK.
	facts := nvidiaLinux()
	facts["sdk"] = map[string]any{}
	_, pl = resolveAndPlan(t, r, facts, nil)
	if len(pl.Unmet) != 1 || !strings.Contains(pl.Unmet[0].Fix, "CUDA Toolkit") || pl.Unmet[0].Line == 0 {
		t.Fatalf("unmet: %+v", pl.Unmet)
	}
}

func TestResolveInputsGiven(t *testing.T) {
	r := loadFixture(t, "llama.cpp.yaml")
	tests := []struct {
		name    string
		facts   expr.Env
		given   map[string]any
		field   string // expected error field, "" = no error
		wantKey string
		want    any
	}{
		{"override choice", nvidiaLinux(), map[string]any{"backend": "cpu"}, "", "backend", "cpu"},
		{"unavailable option", nvidiaLinux(), map[string]any{"backend": "rocm"}, "inputs.backend", "", nil},
		{"unknown option", nvidiaLinux(), map[string]any{"backend": "tpu"}, "inputs.backend", "", nil},
		{"unknown input", nvidiaLinux(), map[string]any{"nope": 1}, "inputs.nope", "", nil},
		{"bool string", nvidiaLinux(), map[string]any{"native_cpu": "false"}, "", "native_cpu", false},
		{"bad bool", nvidiaLinux(), map[string]any{"native_cpu": "maybe"}, "inputs.native_cpu", "", nil},
		{"text from number", nvidiaLinux(), map[string]any{"ref": 5}, "", "ref", "5"},
		{"devices bad index", nvidiaLinux(), map[string]any{"devices": []any{7}}, "inputs.devices", "", nil},
		{"devices not list", nvidiaLinux(), map[string]any{"devices": "all"}, "inputs.devices", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vals, _, err := r.ResolveInputs(tc.facts, tc.given)
			if tc.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				if vals[tc.wantKey] != tc.want {
					t.Fatalf("%s = %#v want %#v", tc.wantKey, vals[tc.wantKey], tc.want)
				}
				return
			}
			pes := ParseErrors(err)
			if len(pes) == 0 || pes[0].Field != tc.field {
				t.Fatalf("err = %v, want field %s", err, tc.field)
			}
		})
	}
}

func TestResolveInputsEarlierInputsVisibleAndHidden(t *testing.T) {
	src := `
recipe: 1
id: t
kind: service
inputs:
  mode: { type: choice, options: [fast, slow], default: slow }
  threads:
    type: number
    min: 1
    max: 8
    default: 4
    step: 1
  fast_opt:
    type: text
    when: "${{ inputs.mode == 'fast' }}"
    default: "t=${{ inputs.threads }}"
  big:
    type: number
    default: "${{ inputs.threads * 2 }}"
launch: { run: [x] }
`
	r, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	vals, views, err := r.ResolveInputs(nil, map[string]any{"threads": 6, "fast_opt": "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	if vals["big"] != 12.0 || vals["threads"] != 6.0 || vals["fast_opt"] != "t=4" && vals["fast_opt"] != "t=6" {
		t.Fatalf("vals %v", vals)
	}
	if views[2].Visible || views[2].Value == "ignored" {
		t.Fatalf("hidden input should keep default: %+v", views[2])
	}
	vals, views, _ = r.ResolveInputs(nil, map[string]any{"mode": "fast", "fast_opt": "mine"})
	if !views[2].Visible || vals["fast_opt"] != "mine" {
		t.Fatalf("visible override: %+v", views[2])
	}
	for _, g := range []map[string]any{{"threads": 0}, {"threads": 9}, {"threads": "x"}, {"threads": true}} {
		_, _, err := r.ResolveInputs(nil, g)
		if pes := ParseErrors(err); len(pes) != 1 || pes[0].Field != "inputs.threads" {
			t.Errorf("given %v: %v", g, err)
		}
	}
	// multiple errors are joined
	_, _, err = r.ResolveInputs(nil, map[string]any{"threads": 0, "mode": "zzz"})
	if len(ParseErrors(err)) != 2 {
		t.Fatalf("joined: %v", err)
	}
}

func TestResolveInputsDefaultsAndTypes(t *testing.T) {
	src := `
recipe: 1
id: t
kind: service
inputs:
  b: { type: bool }
  n: { type: number, min: 3 }
  s: { type: secret }
  p: { type: path, default: /tmp/x }
  d: { type: devices }
  c: { type: choice, options: [{ value: 1, label: One }, { value: 2, label: Two, when: "${{ false }}" }] }
  bad: { type: number, default: "${{ 'x' }}" }
launch: { run: [x] }
`
	r, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	vals, _, err := r.ResolveInputs(nil, nil)
	if pes := ParseErrors(err); len(pes) != 1 || pes[0].Field != "inputs.bad" {
		t.Fatalf("expected only inputs.bad error, got %v", err)
	}
	if vals["b"] != false || vals["n"] != 3.0 || vals["s"] != "" || vals["p"] != "/tmp/x" || vals["c"] != 1 {
		t.Fatalf("vals %#v", vals)
	}
	if d, ok := vals["d"].([]any); !ok || len(d) != 0 {
		t.Fatalf("devices %#v", vals["d"])
	}
	// numeric choice accepts string form
	vals, _, _ = r.ResolveInputs(nil, map[string]any{"c": "1"})
	if vals["c"] != 1 {
		t.Fatalf("choice coerce %#v", vals["c"])
	}
}

func TestPlanWarnings(t *testing.T) {
	src := `
recipe: 1
id: warn
kind: runner
source:
  - git: { repo: "https://gitlab.com/x/y", ref: main }
install:
  - name: Danger
    shell: true
    run: sudo make install && echo done
  - name: Argv sudo
    run: [sudo, apt, install, foo]
  - name: Fine
    run: [make]
update:
  steps:
    - { name: Again, run: [sudo, true] }
launch: { run: [x] }
`
	r, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	pl, err := r.Plan(nil, nil, "/i")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(pl.Warnings, "\n")
	for _, want := range []string{`step "Danger" uses shell`, `step "Danger" uses sudo`, `step "Argv sudo" uses sudo`, `step "Again" uses sudo`, "gitlab.com"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing warning %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, `"Fine"`) {
		t.Errorf("unexpected warning for Fine:\n%s", joined)
	}
	if got := pl.Install[0].Argv; len(got) != 1 || !pl.Install[0].Shell || got[0] != "sudo make install && echo done" {
		t.Errorf("shell argv %q", got)
	}
	if len(pl.Update) != 1 {
		t.Errorf("update %v", pl.Update)
	}
}

func TestPlanHostWarningVariants(t *testing.T) {
	for _, tc := range []struct {
		repo string
		warn bool
	}{
		{"https://github.com/a/b", false},
		{"https://GitHub.com/a/b", false},
		{"https://example.org/a/b.git", true},
		{"git@github.com:a/b.git", false},
		{"git@evil.net:a/b.git", true},
		{"/local/path", true},
	} {
		r := &Recipe{Source: []Source{{Git: &GitSource{Repo: tc.repo}}}}
		pl, err := r.Plan(nil, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := len(pl.Warnings) > 0; got != tc.warn {
			t.Errorf("%s: warnings %v", tc.repo, pl.Warnings)
		}
	}
	r := &Recipe{Source: []Source{{Release: &ReleaseSource{GitHub: "a/b", Asset: "https://cdn.example.com/x.tgz"}}}}
	if pl, _ := r.Plan(nil, nil, ""); len(pl.Warnings) != 1 {
		t.Errorf("asset url warning: %v", pl.Warnings)
	}
}

func TestPlanErrors(t *testing.T) {
	cases := map[string]string{
		"step resolves empty": `
install:
  - { name: E, run: [{ arg: x, when: "${{ false }}" }] }`,
		"interpolation list": `
install:
  - { name: E, run: ["${{ [1,2] }}"] }`,
		"bad when runtime": `
install:
  - { name: E, when: "${{ l[5] == 1 }}", run: [x] }`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			r, err := Parse([]byte("recipe: 1\nid: e\nkind: runner\nlaunch: { run: [x] }\n" + body))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Plan(expr.Env{"l": []any{1}}, nil, "/i"); err == nil {
				t.Fatal("expected plan error")
			}
		})
	}
}

func TestComfyUI(t *testing.T) {
	r := loadFixture(t, "comfyui.yaml")
	facts := nvidiaLinux()
	facts["tools"].(map[string]any)["uv"] = "/usr/bin/uv"
	vals, _, err := r.ResolveInputs(facts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if vals["python"] != "3.12" || vals["listen_all"] != false || vals["vram_mode"] != "normal" || vals["threads"] != 16.0 {
		t.Fatalf("vals %#v", vals)
	}
	pl, err := r.Plan(facts, vals, "/data/comfy")
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Unmet) != 0 || pl.Binary != "/data/comfy/.venv/bin/python" || len(pl.Install) != 3 {
		t.Fatalf("plan: %+v", pl)
	}
	if got := pl.Install[0].Argv; !reflect.DeepEqual(got, []string{"uv", "venv", "--python", "3.12", ".venv"}) {
		t.Fatalf("venv argv %q", got)
	}
	if pl.Install[1].Env["VIRTUAL_ENV"] != "/data/comfy/.venv" {
		t.Fatalf("env %v", pl.Install[1].Env)
	}
	if !pl.Install[2].Shell || len(pl.Warnings) != 1 {
		t.Fatalf("shell step: %+v warnings %v", pl.Install[2], pl.Warnings)
	}
	// windows drops the unix-only step
	facts["os"] = "windows"
	if pl, _ = r.Plan(facts, vals, "C:/c"); len(pl.Install) != 2 || len(pl.Warnings) != 0 {
		t.Fatalf("windows plan: %d steps, warnings %v", len(pl.Install), pl.Warnings)
	}
	// uv missing -> unmet
	delete(facts["tools"].(map[string]any), "uv")
	if pl, _ = r.Plan(facts, vals, "/c"); len(pl.Unmet) != 1 {
		t.Fatalf("unmet %+v", pl.Unmet)
	}

	env := expr.Env{"port": 8188, "binary": "/data/comfy/.venv/bin/python"}
	argv, environ, err := r.LaunchArgv(env, []Param{{Key: "vram", Value: "low"}})
	if err != nil || !reflect.DeepEqual(argv, []string{"/data/comfy/.venv/bin/python", "main.py", "--port", "8188", "--vram", "low"}) || len(environ) != 0 {
		t.Fatalf("argv %q env %v err %v", argv, environ, err)
	}
	env["inputs"] = map[string]any{"listen_all": true}
	argv, _, _ = r.LaunchArgv(env, nil)
	if !reflect.DeepEqual(argv, []string{"/data/comfy/.venv/bin/python", "main.py", "--listen", "0.0.0.0", "--port", "8188"}) {
		t.Fatalf("listen argv %q", argv)
	}
	u, code, err := r.HealthURL(env)
	if err != nil || u != "http://127.0.0.1:8188/system_stats" || code != 200 {
		t.Fatalf("health %q %d %v", u, code, err)
	}
	if r.Lifecycle.Prefer != "free" {
		t.Fatal("prefer")
	}
}

func TestLaunchArgvMapping(t *testing.T) {
	mk := func(style, extra string) *Recipe {
		src := "recipe: 1\nid: l\nkind: runner\nlaunch:\n  run: [bin, --port, \"${{ port }}\"]\n  env: { HOME2: \"${{ home }}\" }\n  params:\n    style: " + style + "\n" + extra
		r, err := Parse([]byte(src))
		if err != nil {
			t.Fatalf("parse: %v\n%s", err, src)
		}
		return r
	}
	env := expr.Env{"port": 9000, "home": "/h"}
	params := []Param{
		{Key: "ctx-size", Value: "4096"},
		{Key: "model", Value: "/m/a b.gguf"},
		{Key: "flash-attn", Flag: true},
		{Key: "prompt", Value: "hello world"},
		{Key: "extra", Value: "x y z"},
		{Key: "empty", Value: ""},
	}
	tests := []struct {
		name  string
		style string
		extra string
		want  []string
	}{
		{"gnu", "gnu", "    rename: { model: -m }\n", []string{"bin", "--port", "9000", "--ctx-size", "4096", "-m", "/m/a b.gguf", "--flash-attn", "--prompt", "hello world", "--extra", "x y z", "--empty", ""}},
		{"equals", "equals", "    rename: { model: -m }\n", []string{"bin", "--port", "9000", "--ctx-size=4096", "-m=/m/a b.gguf", "--flash-attn", "--prompt=hello world", "--extra=x y z", "--empty="}},
		{"single-dash", "single-dash", "", []string{"bin", "--port", "9000", "-ctx-size", "4096", "-model", "/m/a b.gguf", "-flash-attn", "-prompt", "hello world", "-extra", "x y z", "-empty", ""}},
		{"positional", "gnu", "    positional: [prompt, missing, model]\n", []string{"bin", "--port", "9000", "--ctx-size", "4096", "--flash-attn", "--extra", "x y z", "--empty", "", "hello world", "/m/a b.gguf"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			argv, environ, err := mk(tc.style, tc.extra).LaunchArgv(env, params)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(argv, tc.want) {
				t.Fatalf("argv\n got %q\nwant %q", argv, tc.want)
			}
			if environ["HOME2"] != "/h" {
				t.Fatalf("env %v", environ)
			}
		})
	}
	if _, _, err := mk("gnu", "").LaunchArgv(env, []Param{{Key: ""}}); err == nil {
		t.Error("empty key must fail")
	}
	if u, c, err := mk("gnu", "").HealthURL(env); u != "" || c != 0 || err != nil {
		t.Errorf("no health: %q %d %v", u, c, err)
	}
}

func TestArgForms(t *testing.T) {
	src := `
recipe: 1
id: a
kind: runner
install:
  - name: S
    run:
      - plain
      - 42
      - { arg: one }
      - { args: [two, three], when: "${{ os == 'linux' }}" }
      - { args: [never], when: "${{ os == 'plan9' }}" }
launch: { run: [x] }
`
	r, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	pl, err := r.Plan(expr.Env{"os": "linux"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"plain", "42", "one", "two", "three"}; !reflect.DeepEqual(pl.Install[0].Argv, want) {
		t.Fatalf("argv %q", pl.Install[0].Argv)
	}
}

func TestParseErrors(t *testing.T) {
	const head = "recipe: 1\nid: x\nkind: runner\nlaunch: { run: [x] }\n"
	tests := []struct {
		name  string
		src   string
		field string
		line  int
		msg   string
	}{
		{"empty", "", "", 0, "empty"},
		{"yaml syntax", "recipe: 1\nid: [x\n", "", 0, ""},
		{"not mapping", "- a\n- b\n", "", 1, "mapping"},
		{"unknown top field", head + "bogus: 1\n", "bogus", 5, "unknown field"},
		{"bad format", "recipe: 2\nid: x\nkind: runner\nlaunch: { run: [x] }\n", "recipe", 1, "unsupported"},
		{"missing id", "recipe: 1\nkind: runner\nlaunch: { run: [x] }\n", "id", 0, "missing"},
		{"bad id", "recipe: 1\nid: Bad_ID\nkind: runner\nlaunch: { run: [x] }\n", "id", 2, "invalid id"},
		{"bad kind", "recipe: 1\nid: x\nkind: daemon\nlaunch: { run: [x] }\n", "kind", 3, "invalid kind"},
		{"missing launch", "recipe: 1\nid: x\nkind: runner\n", "launch", 0, "missing"},
		{"empty launch run", "recipe: 1\nid: x\nkind: runner\nlaunch: { run: [] }\n", "launch.run", 4, "empty"},
		{"bad input type", head + "inputs:\n  a: { type: slider }\n", "inputs.a.type", 6, "invalid input type"},
		{"missing input type", head + "inputs:\n  a: { label: x }\n", "inputs.a.type", 0, "missing"},
		{"bad input name", head + "inputs:\n  'a b': { type: text }\n", "inputs.a b", 6, "invalid input name"},
		{"input unknown key", head + "inputs:\n  a:\n    type: text\n    colour: red\n", "inputs.a.colour", 8, "unknown field"},
		{"choice no options", head + "inputs:\n  a: { type: choice }\n", "inputs.a.options", 0, "options"},
		{"options on text", head + "inputs:\n  a: { type: text, options: [x] }\n", "inputs.a.options", 0, "only valid"},
		{"min>max", head + "inputs:\n  a: { type: number, min: 5, max: 1 }\n", "inputs.a", 0, "min"},
		{"duplicate key", head + "inputs:\n  a: { type: text }\n  a: { type: text }\n", "inputs.a", 7, "duplicate"},
		{"bad template", head + "binary: \"${{ 1 + }}\"\n", "binary", 5, "expression"},
		{"unterminated template", head + "binary: \"${{ x\"\n", "binary", 5, "unterminated"},
		{"bad when", head + "install:\n  - { run: [a], when: \"${{ ( }}\" }\n", "install[0].when", 0, "expression"},
		{"run string without shell", head + "install:\n  - { run: make }\n", "install[0].run", 0, "shell: true"},
		{"run missing", head + "install:\n  - { name: x }\n", "install[0].run", 0, "missing"},
		{"shell multiple", head + "install:\n  - { shell: true, run: [a, b] }\n", "install[0].run", 0, "single string"},
		{"arg both", head + "install:\n  - { run: [{ arg: a, args: [b] }] }\n", "install[0].run[0]", 0, "exactly one"},
		{"arg none", head + "install:\n  - { run: [{ when: x }] }\n", "install[0].run[0]", 0, "exactly one"},
		{"arg unknown key", head + "install:\n  - { run: [{ arg: a, wen: x }] }\n", "install[0].run[0].wen", 0, "unknown"},
		{"arg nested list", head + "install:\n  - { run: [[a]] }\n", "install[0].run[0]", 0, "string or"},
		{"progress groups", head + "install:\n  - { run: [a], progress: { regex: '\\d+' } }\n", "install[0].progress.regex", 0, "capture group"},
		{"progress invalid", head + "install:\n  - { run: [a], progress: { regex: '(' } }\n", "install[0].progress.regex", 0, "invalid regex"},
		{"source both", head + "source:\n  - { git: { repo: a }, release: { github: o/r } }\n", "source[0]", 0, "exactly one"},
		{"source none", head + "source:\n  - { when: x }\n", "source[0]", 0, "exactly one"},
		{"release repo", head + "source:\n  - { release: { github: notarepo } }\n", "source[0].release.github", 0, "owner/repo"},
		{"requires no check", head + "requires:\n  - { fix: x }\n", "requires[0].check", 0, "missing"},
		{"bad style", "recipe: 1\nid: x\nkind: runner\nlaunch:\n  run: [x]\n  params: { style: posix }\n", "launch.params.style", 6, "invalid style"},
		{"bad duration", "recipe: 1\nid: x\nkind: runner\nlaunch:\n  run: [x]\n  ready_timeout: soon\n", "launch.ready_timeout", 6, "duration"},
		{"bad expect", "recipe: 1\nid: x\nkind: runner\nlaunch:\n  run: [x]\n  health: { http: u, expect: 7 }\n", "launch.health.expect", 6, "status"},
		{"bad prefer", head + "lifecycle: { prefer: maybe }\n", "lifecycle.prefer", 5, "prefer"},
		{"bad signal", head + "lifecycle: { stop: { signal: HUP } }\n", "lifecycle.stop.signal", 5, "signal"},
		{"bad reuse", head + "update: { reuse: other }\n", "update.reuse", 5, "reuse"},
		{"alias", "recipe: 1\nid: x\nkind: runner\nx: &a [1]\nlaunch: { run: [x] }\n", "", 4, "anchors"},
		{"type error", "recipe: 1\nid: x\nkind: [a]\nlaunch: { run: [x] }\n", "kind", 3, "a list"},
		{"bool error", head + "inputs:\n  a: { type: text, advanced: sure }\n", "inputs.a.advanced", 6, "true or false"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Parse([]byte(tc.src))
			if err == nil {
				t.Fatalf("expected error, got recipe %+v", r)
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("not a ParseError: %T %v", err, err)
			}
			found := false
			for _, e := range ParseErrors(err) {
				if e.Field == tc.field && (tc.line == 0 || e.Line == tc.line) && strings.Contains(e.Message, tc.msg) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no error matching field=%q line=%d msg=%q in: %v", tc.field, tc.line, tc.msg, err)
			}
		})
	}
}

func TestParseMultipleErrorsAndLimits(t *testing.T) {
	_, err := Parse([]byte("recipe: 1\nid: BAD\nkind: nope\nlaunch: { run: [x] }\nbogus: 1\n"))
	if n := len(ParseErrors(err)); n != 3 {
		t.Fatalf("want 3 errors, got %d: %v", n, err)
	}
	if !strings.Contains(err.Error(), "line 2: id:") {
		t.Fatalf("message format: %v", err)
	}
	if _, err := Parse(make([]byte, maxRecipeBytes+1)); err == nil {
		t.Fatal("oversize must fail")
	}
	var b strings.Builder
	b.WriteString("recipe: 1\nid: x\nkind: runner\nlaunch: { run: [x] }\n")
	for i := 0; i < 100; i++ {
		b.WriteString("bogus" + strings.Repeat("a", i) + ": 1\n")
	}
	_, err = Parse([]byte(b.String()))
	if n := len(ParseErrors(err)); n > maxErrors+1 || n < maxErrors {
		t.Fatalf("error cap: %d", n)
	}
}

func TestDefaultsAndRawNodes(t *testing.T) {
	r, err := Parse([]byte(`
recipe: 1
id: min
kind: service
launch: { run: [bin] }
actions:
  - { id: x, anything: [1, 2, { deep: true }] }
mount: { path: app, websocket: true }
provides: [{ protocol: openai, features: [chat] }]
`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "min" || r.Lifecycle.Prefer != "stop" || r.Lifecycle.Stop.Signal != "TERM" || r.Lifecycle.Stop.Grace.Seconds() != 10 ||
		r.Launch.ReadyTimeout.Minutes() != 10 || r.Launch.Params.Style != "gnu" || r.Launch.Health.Expect != 200 {
		t.Fatalf("defaults: %+v", r)
	}
	if r.Actions.IsZero() || !r.Panels.IsZero() {
		t.Fatal("raw nodes")
	}
	if r.Mount == nil || r.Mount.Path != "app" || r.Mount.UI != "prefix" || !r.Mount.WebSocket ||
		r.Mount.Upstream != "http://127.0.0.1:${{ port }}" || len(r.Provides) != 1 || r.Provides[0].Protocol != "openai" {
		t.Fatalf("mount/provides: %+v %+v", r.Mount, r.Provides)
	}
	pl, err := r.Plan(nil, nil, "/x")
	if err != nil || pl.Source != nil || len(pl.Install) != 0 {
		t.Fatalf("empty plan: %+v %v", pl, err)
	}
}

func TestAllScalarsAsStrings(t *testing.T) {
	r, err := Parse([]byte("recipe: 1\nid: s\nkind: runner\nversion: 1.2\nlaunch:\n  run: [bin, -j, 8, true, null]\n"))
	if err != nil {
		t.Fatal(err)
	}
	argv, _, err := r.LaunchArgv(nil, nil)
	if err != nil || !reflect.DeepEqual(argv, []string{"bin", "-j", "8", "true", ""}) || r.Version != "1.2" {
		t.Fatalf("%q %v", argv, err)
	}
}

func FuzzParse(f *testing.F) {
	for _, name := range []string{"llama.cpp.yaml", "comfyui.yaml"} {
		if data, err := readTestdata(name); err == nil {
			f.Add(data)
		}
	}
	for _, s := range []string{
		"", "recipe: 1", "recipe: 1\nid: x\nkind: runner\nlaunch: { run: [x] }\n",
		"- a", "{", "recipe: 1\nid: x\nkind: runner\nlaunch: { run: [\"${{ \" ] }\n",
		"x: &a [*a]", "recipe: 1\ninputs: { a: { type: choice, options: [1, {value: 2}] } }\n",
		"recipe: 1\nid: x\nkind: service\ninstall: [{ run: [{ args: [a], when: x }] }]\nlaunch: { run: [x] }\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := Parse(data)
		if err != nil {
			_ = err.Error()
			_ = ParseErrors(err)
			return
		}
		// A parsed recipe must survive the rest of the pipeline without panics.
		facts := expr.Env{"os": "linux", "arch": "amd64", "gpus": []any{}}
		vals, _, _ := r.ResolveInputs(facts, nil)
		_, _ = r.Plan(facts, vals, "/i")
		_, _, _ = r.LaunchArgv(expr.Env{"port": 1}, []Param{{Key: "k", Value: "v"}})
		_, _, _ = r.HealthURL(expr.Env{"port": 1})
		_ = r.Hash()
	})
}

func TestMountProvidesErrors(t *testing.T) {
	for _, extra := range []string{
		"mount: { path: v1 }",
		"mount: { path: Bad_Name }",
		"mount: { ui: prefix }",
		"mount: { path: x, ui: port }",
		"mount: { path: x, bogus: 1 }",
		"provides: [{ protocol: grpc }]",
		"provides: [{ protocol: openai }, { protocol: openai }]",
		"provides: openai",
	} {
		if _, err := Parse([]byte("recipe: 1\nid: m\nkind: service\nlaunch: { run: [bin] }\n" + extra + "\n")); err == nil {
			t.Errorf("accepted %q", extra)
		}
	}
}

func TestLifecycleCleanup(t *testing.T) {
	r, err := Parse([]byte(`recipe: 1
id: cl
kind: runner
launch: { run: [bin] }
lifecycle:
  prefer: stop
  stop: { signal: TERM, grace: 5s }
  cleanup:
    exec: { argv: ["sh", "-c", "rm -f /tmp/test_*.mmap"], timeout: 10s }
`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Lifecycle.Cleanup.IsZero() {
		t.Fatal("expected non-zero lifecycle.cleanup")
	}
}

func TestConfigFiles(t *testing.T) {
	r, err := Parse([]byte(`recipe: 1
id: svc
kind: service
launch: { run: [bin] }
config_files:
  - { label: "Main config", path: "config.yaml" }
  - { label: "Subdir config", path: "conf/server.toml" }
  - { label: "Absolute config", path: "/etc/svc/app.conf" }
`))
	if err != nil {
		t.Fatal(err)
	}
	want := []ConfigFile{
		{Label: "Main config", Path: "config.yaml"},
		{Label: "Subdir config", Path: "conf/server.toml"},
		{Label: "Absolute config", Path: "/etc/svc/app.conf"},
	}
	if !reflect.DeepEqual(r.ConfigFiles, want) {
		t.Fatalf("ConfigFiles = %+v, want %+v", r.ConfigFiles, want)
	}

	badCases := []struct {
		name  string
		extra string
		field string
	}{
		{"not a list", "config_files: { label: a, path: b }", "config_files"},
		{"item not a mapping", "config_files: [foo]", "config_files[0]"},
		{"unknown key", "config_files: [{ label: a, path: b, extra: 1 }]", "config_files[0].extra"},
		{"missing label", "config_files: [{ path: config.yaml }]", "config_files[0].label"},
		{"empty label", "config_files: [{ label: '', path: config.yaml }]", "config_files[0].label"},
		{"non-scalar label", "config_files: [{ label: [a], path: config.yaml }]", "config_files[0].label"},
		{"missing path", "config_files: [{ label: Main }]", "config_files[0].path"},
		{"empty path", "config_files: [{ label: Main, path: '' }]", "config_files[0].path"},
		{"whitespace path", "config_files: [{ label: Main, path: '   ' }]", "config_files[0].path"},
		{"non-scalar path", "config_files: [{ label: Main, path: [a] }]", "config_files[0].path"},
		{"dotdot prefix", "config_files: [{ label: Main, path: '../secret.yaml' }]", "config_files[0].path"},
		{"dotdot nested", "config_files: [{ label: Main, path: 'a/../../secret.yaml' }]", "config_files[0].path"},
		{"dotdot mid", "config_files: [{ label: Main, path: 'a/../b.yaml' }]", "config_files[0].path"},
		{"dotdot bare", "config_files: [{ label: Main, path: '..' }]", "config_files[0].path"},
		{"dotdot backslash", "config_files: [{ label: Main, path: '..\\\\secret.yaml' }]", "config_files[0].path"},
		{"dot bare", "config_files: [{ label: Main, path: '.' }]", "config_files[0].path"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte("recipe: 1\nid: svc\nkind: service\nlaunch: { run: [bin] }\n" + tc.extra + "\n"))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			pes := ParseErrors(err)
			found := false
			for _, pe := range pes {
				if pe.Field == tc.field {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected error on field %q, got %v", tc.field, err)
			}
		})
	}
}

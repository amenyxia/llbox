package catalog

import (
	"github.com/amenyxia/llbox/internal/action"
	"github.com/amenyxia/llbox/internal/panel"

	"testing"

	"github.com/amenyxia/llbox/internal/expr"
)

// Every built-in recipe must parse and plan against representative machines.
func TestBuiltinRecipesPlan(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.List()) < 4 {
		t.Fatalf("only %d recipes", len(c.List()))
	}
	machines := testMachines
	want := map[string]map[string]string{ // machine → llama.cpp method/backend
		"linux-nvidia": {"method": "build", "backend": "cuda"},
		"mac-m2":       {"method": "build", "backend": "metal"},
		"windows-bare": {"method": "prebuilt", "backend": "cuda"},
	}
	for _, e := range c.List() {
		r, _ := c.Get(e.ID)
		for name, env := range machines {
			vals, _, err := r.ResolveInputs(env, nil)
			if err != nil {
				t.Errorf("%s on %s: inputs: %v", e.ID, name, err)
				continue
			}
			plan, err := r.Plan(env, vals, "/x")
			if err != nil {
				t.Errorf("%s on %s: plan: %v", e.ID, name, err)
				continue
			}
			if e.ID == "llama.cpp" {
				for k, v := range want[name] {
					if vals[k] != v {
						t.Errorf("llama.cpp on %s: %s=%v want %s", name, k, vals[k], v)
					}
				}
				if len(plan.Unmet) > 0 {
					t.Errorf("llama.cpp on %s: unmet %v", name, plan.Unmet)
				}
				if plan.Source == nil {
					t.Errorf("llama.cpp on %s: no source", name)
				}
			}
			t.Logf("%s on %s: inputs=%v unmet=%d steps=%d warnings=%v", e.ID, name, vals, len(plan.Unmet), len(plan.Install), plan.Warnings)
		}
	}
}

func TestParamsCatalogs(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	// Every recipe's params catalog must exist and parse.
	for _, e := range c.List() {
		r, _ := c.Get(e.ID)
		if r.Params == nil || r.Params.Catalog == "" {
			continue
		}
		if _, err := Params(r.Params.Catalog); err != nil {
			t.Errorf("%s: %v", e.ID, err)
		}
	}
	lc, err := Params("llama-server")
	if err != nil {
		t.Fatal(err)
	}
	if lc.Canonical("c") != "ctx-size" {
		t.Fatalf("alias c -> %q", lc.Canonical("c"))
	}
	if _, err := Params("../x"); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestActionsAndPanels(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range c.List() {
		r, _ := c.Get(e.ID)
		acts, err := action.Parse(r.Actions)
		if err != nil {
			t.Errorf("%s actions: %v", e.ID, err)
			continue
		}
		ps, err := panel.Parse(r.Panels)
		if err != nil {
			t.Errorf("%s panels: %v", e.ID, err)
			continue
		}
		for _, ref := range panel.ActionRefs(ps) {
			if action.Find(acts, ref) == nil {
				t.Errorf("%s: panel references unknown action %q", e.ID, ref)
			}
		}
	}
}

// testMachines are representative machines recipes must plan on.
var testMachines = map[string]expr.Env{
	"linux-nvidia": {
		"os": "linux", "arch": "amd64", "ram": int64(64 << 30),
		"cpu":   map[string]any{"threads": 32, "cores": 16, "flags": []any{"avx2"}},
		"gpus":  []any{map[string]any{"index": 0, "vendor": "nvidia", "name": "RTX 5070 Ti", "vram": int64(16 << 30), "cuda_arch": "120"}},
		"sdk":   map[string]any{"cuda": "13.4", "rocm": "", "vulkan": "1.4", "metal": false, "xcode": ""},
		"tools": map[string]any{"git": "/usr/bin/git", "cmake": "/usr/bin/cmake", "cxx": "/usr/bin/c++", "uv": "/usr/bin/uv"},
	},
	"mac-m2": {
		"os": "darwin", "arch": "arm64", "ram": int64(16 << 30),
		"cpu":   map[string]any{"threads": 10, "cores": 10, "flags": []any{"neon"}},
		"gpus":  []any{map[string]any{"index": 0, "vendor": "apple", "name": "Apple M2 Pro", "vram": int64(11 << 30), "unified": true, "cuda_arch": ""}},
		"sdk":   map[string]any{"cuda": "", "rocm": "", "vulkan": "", "metal": true, "xcode": "/Library/Developer/CommandLineTools"},
		"tools": map[string]any{"git": "/usr/bin/git", "cmake": "/opt/homebrew/bin/cmake", "cxx": "/usr/bin/c++", "uv": "/u/uv"},
	},
	"windows-bare": {
		"os": "windows", "arch": "amd64", "ram": int64(32 << 30),
		"cpu":   map[string]any{"threads": 8, "cores": 4, "flags": []any{}},
		"gpus":  []any{map[string]any{"index": 0, "vendor": "nvidia", "name": "RTX 3060", "vram": int64(12 << 30), "cuda_arch": "86"}},
		"sdk":   map[string]any{"cuda": "", "rocm": "", "vulkan": "", "metal": false, "xcode": ""},
		"tools": map[string]any{},
	},
}

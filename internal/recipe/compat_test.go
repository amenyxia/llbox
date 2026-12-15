package recipe

import (
	"testing"

	"github.com/amenyxia/llbox/internal/expr"
)

func TestCheckRequirements(t *testing.T) {
	reqs := []Requirement{
		{Check: `${{ os == "linux" }}`, Fix: "Linux only."},
		{Check: `${{ any(gpus, .vendor == "nvidia" && .cuda_arch in ["120", "121"]) }}`, Fix: "Needs NVIDIA Blackwell GPU."},
		{Check: `${{ inputs.method != "build" || tools.cmake != nil }}`, Fix: "Install CMake."},
	}

	// Machine with Linux + RTX 5090 (sm_120) and no inputs supplied:
	// input-dependent check is skipped cleanly, hardware checks pass.
	ok, unmet := CheckRequirements(reqs, expr.Env{
		"os":   "linux",
		"gpus": []any{map[string]any{"vendor": "nvidia", "cuda_arch": "120"}},
		"tools": map[string]any{},
	}, nil)
	if !ok || len(unmet) != 0 {
		t.Fatalf("expected compatible on Blackwell Linux, got ok=%v unmet=%v", ok, unmet)
	}

	// Machine with macOS + Apple GPU: fails both os and Blackwell checks.
	ok, unmet = CheckRequirements(reqs, expr.Env{
		"os":    "darwin",
		"gpus":  []any{map[string]any{"vendor": "apple", "cuda_arch": ""}},
		"tools": map[string]any{},
	}, nil)
	if ok || len(unmet) != 2 {
		t.Fatalf("expected 2 unmet requirements on macOS, got ok=%v unmet=%v", ok, unmet)
	}
	if unmet[0] != "Linux only." || unmet[1] != "Needs NVIDIA Blackwell GPU." {
		t.Fatalf("unexpected unmet messages: %v", unmet)
	}

	// With inputs supplied (method=build, missing cmake): catches missing tool.
	ok, unmet = CheckRequirements(reqs, expr.Env{
		"os":    "linux",
		"gpus":  []any{map[string]any{"vendor": "nvidia", "cuda_arch": "120"}},
		"tools": map[string]any{},
	}, map[string]any{"method": "build"})
	if ok || len(unmet) != 1 || unmet[0] != "Install CMake." {
		t.Fatalf("expected Install CMake unmet, got ok=%v unmet=%v", ok, unmet)
	}
}

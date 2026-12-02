package recipe

import (
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/problem"
)

const planCheckRecipe = `recipe: 1
id: demo
name: Demo
version: "1"
kind: service
binary: bin/x
inputs:
  mode: { type: choice, options: [{ value: fast, label: Fast }, { value: slow, label: Slow }], default: fast }
requires:
  - check: ${{ tools.cmake }}
    fix: Install CMake first.
source:
  - when: ${{ inputs.mode == 'never' && os == 'plan9' }}
    git: { repo: "https://github.com/example/x", ref: main }
install:
  - name: build
    run: ["make", "${{ inputs.threads }}"]
launch:
  run: ["${{ binary }}"]
`

func at(ps []problem.Problem, line int, contains string) bool {
	for _, p := range ps {
		if p.Line == line && strings.Contains(p.Message, contains) {
			return p.Severity == problem.Warning
		}
	}
	return false
}

func TestCheckPlanWarnsAtTheLine(t *testing.T) {
	facts := map[string]any{"os": "linux", "tools": map[string]any{}}
	ps := CheckPlan([]byte(planCheckRecipe), facts)
	if !at(ps, 10, "CMake") {
		t.Errorf("unmet requirement should be at line 10: %+v", ps)
	}
	if !at(ps, 12, "nothing to download") {
		t.Errorf("no matching source should be at line 12: %+v", ps)
	}
	if !at(ps, 17, `"threads"`) {
		t.Errorf("unknown input should be at line 17: %+v", ps)
	}
	for _, p := range ps {
		if p.Severity != problem.Warning {
			t.Errorf("planning problems are warnings: %+v", p)
		}
	}
	// With the tool present and a source that fits, only the input remains.
	ok := strings.Replace(planCheckRecipe, "inputs.mode == 'never' && os == 'plan9'", "os == 'linux'", 1)
	ps = CheckPlan([]byte(ok), map[string]any{"os": "linux", "tools": map[string]any{"cmake": "/usr/bin/cmake"}})
	if len(ps) != 1 || !at(ps, 17, "threads") {
		t.Fatalf("after fixing: %+v", ps)
	}
	// Text that doesn't parse is the other check's business.
	if got := CheckPlan([]byte("id: ["), facts); got != nil {
		t.Fatalf("broken text: %+v", got)
	}
}

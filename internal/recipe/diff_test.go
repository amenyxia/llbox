package recipe

import (
	"strings"
	"testing"
)

const diffBase = `recipe: 1
id: demo
name: Demo
version: "1"
kind: service
inputs:
  mode: { type: choice, label: Mode, default: fast, options: [fast, slow] }
install:
  - name: Fetch
    run: [echo, one]
  - name: Build
    run: [echo, build]
binary: demo.bin
launch:
  run: ["${{ binary }}"]
`

func mustParse(t *testing.T, s string) *Recipe {
	t.Helper()
	r, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDiff(t *testing.T) {
	a := mustParse(t, diffBase)
	// Same recipe with extra blank lines and a comment: nothing changed.
	b := mustParse(t, "# hello\n\n"+strings.Replace(diffBase, "inputs:\n", "\n\ninputs:\n", 1))
	if got := Diff(a, b); len(got) != 0 {
		t.Fatalf("moved lines are not changes: %v", got)
	}

	next := strings.NewReplacer(
		"version: \"1\"", "version: \"2\"",
		"run: [echo, one]", "run: [echo, uno]",
		"  - name: Build\n    run: [echo, build]\n", "  - name: Compile\n    run: [echo, build]\n",
		"  mode: { type: choice, label: Mode, default: fast, options: [fast, slow] }\n",
		"  mode: { type: choice, label: Mode, default: fast, options: [fast, slow, auto] }\n  gpu: { type: bool, label: Use the GPU, default: true }\n",
		"binary: demo.bin", "binary: bin/demo",
	).Replace(diffBase)
	got := strings.Join(Diff(a, mustParse(t, next)), "\n")
	for _, want := range []string{
		`New option "Use the GPU" (default: true)`,
		`The option "Mode" changed`,
		`Install step "Fetch" changed`,
		`Install step "Compile" is new`,
		`Install step "Build" is gone`,
		"The program it runs is found differently",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "How it starts") {
		t.Errorf("launch didn't change:\n%s", got)
	}
}

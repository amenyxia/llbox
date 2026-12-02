package recipe

import (
	"fmt"
	"regexp"
	"strings"

	yaml "gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/problem"
)

var inputRefRe = regexp.MustCompile(`\binputs\.([A-Za-z_][A-Za-z0-9_]*)`)

// CheckPlan reports, as warnings at the line they come from, what planning
// the recipe src on a computer described by facts would run into: unmet
// requirements, nothing in `source` that fits, expressions that don't work,
// and references to inputs the recipe doesn't have. src must already parse
// (see Check); otherwise nothing is reported.
//
// It only evaluates: it fetches nothing, writes nothing and starts nothing.
// Resolving inputs and planning are pure expression evaluation (see
// internal/expr), and the facts are handed in already detected.
func CheckPlan(src []byte, facts expr.Env) []problem.Problem {
	r, err := Parse(src)
	if err != nil || r == nil {
		return nil
	}
	var doc yaml.Node
	_ = yaml.Unmarshal(src, &doc)
	var out []problem.Problem
	warn := func(line, col int, format string, a ...any) {
		out = append(out, problem.Warn(line, col, fmt.Sprintf(format, a...)))
	}

	out = append(out, unknownInputRefs(&doc, r)...)

	values, _, err := r.ResolveInputs(facts, nil)
	for _, pe := range ParseErrors(err) {
		warn(pe.Line, pe.Column, "On this computer this choice can't be worked out: %s", plain(pe))
	}
	plan, err := r.Plan(facts, values, "<install dir>")
	if err != nil {
		if pes := ParseErrors(err); len(pes) > 0 {
			for _, pe := range pes {
				warn(pe.Line, pe.Column, "Installing this here would fail: %s", plain(pe))
			}
		} else {
			line, col := problem.At(&doc, problem.LeadingField(err.Error()))
			warn(line, col, "Installing this here would fail: %s", err.Error())
		}
		return out
	}
	for _, u := range plan.Unmet {
		what := strings.TrimSpace(u.Fix)
		if what == "" {
			what = "the check " + u.Check + " fails"
		}
		warn(u.Line, 0, "This computer doesn't meet this requirement: %s", what)
	}
	if len(r.Source) > 0 && plan.Source == nil {
		line, col := problem.At(&doc, "source")
		warn(line, col, "None of the choices under source fits this computer, so there would be nothing to download here.")
	}
	return out
}

// unknownInputRefs finds ${{ inputs.name }} where no input is called name.
func unknownInputRefs(doc *yaml.Node, r *Recipe) []problem.Problem {
	declared := map[string]bool{}
	for _, in := range r.Inputs {
		declared[in.Name] = true
	}
	var out []problem.Problem
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode && strings.Contains(n.Value, "${{") {
			seen := map[string]bool{}
			for _, m := range inputRefRe.FindAllStringSubmatch(n.Value, -1) {
				if declared[m[1]] || seen[m[1]] {
					continue
				}
				seen[m[1]] = true
				out = append(out, problem.Warn(n.Line, n.Column, fmt.Sprintf("This refers to an input called %q, but the recipe has no input with that name.", m[1])))
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(doc)
	return out
}

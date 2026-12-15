package recipe

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/amenyxia/llbox/internal/expr"
)

// ResolvedStep is a Step with every template resolved and conditional
// arguments applied.
type ResolvedStep struct {
	Name     string            `json:"name"`
	Argv     []string          `json:"argv"` // Shell: a single element (the script)
	Shell    bool              `json:"shell,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Dir      string            `json:"dir,omitempty"`
	Progress string            `json:"progress,omitempty"` // regex or ""
}

// Plan is the fully resolved install description for one set of inputs.
type Plan struct {
	Inputs   map[string]any `json:"inputs"`
	Unmet    []Requirement  `json:"unmet"`  // requirements whose check failed (Fix resolved)
	Source   *Source        `json:"source"` // first source whose When holds, templates resolved (When kept as written); nil if none
	Install  []ResolvedStep `json:"install"`
	Update   []ResolvedStep `json:"update"` // reuse: install -> the install steps, then update.steps
	Pull     bool           `json:"pull"`
	Binary   string         `json:"binary"`
	Warnings []string       `json:"warnings"` // shell steps, sudo, non-GitHub download hosts
}

// CheckCompatibility evaluates a recipe's requires checks against machine
// facts (using default input values). Checks that depend on an unset input
// are skipped so required text inputs don't produce false negatives in the
// catalog listing.
func (r *Recipe) CheckCompatibility(facts expr.Env) (compatible bool, reasons []string) {
	if len(r.Requires) == 0 {
		return true, nil
	}
	return CheckRequirements(r.Requires, facts, r.defaultInputValues(facts))
}

// CheckRequirements evaluates a list of Requirement checks against facts and
// optional default inputs. Returns true when every evaluable requirement holds.
func CheckRequirements(reqs []Requirement, facts expr.Env, inputs map[string]any) (compatible bool, reasons []string) {
	if len(reqs) == 0 {
		return true, nil
	}
	env := copyEnv(facts)
	if inputs == nil {
		inputs = map[string]any{}
	}
	env["inputs"] = inputs
	for _, req := range reqs {
		ok, err := evalWhen(req.Check, env)
		if err != nil {
			// Skip checks that reference inputs not yet filled in.
			continue
		}
		if ok {
			continue
		}
		fix, err := expr.Interpolate(req.Fix, env)
		if err != nil || strings.TrimSpace(fix) == "" {
			fix = req.Fix
		}
		reasons = append(reasons, fix)
	}
	return len(reasons) == 0, reasons
}

func (r *Recipe) defaultInputValues(facts expr.Env) map[string]any {
	vals, _, _ := r.ResolveInputs(facts, nil)
	if vals == nil {
		vals = map[string]any{}
	}
	return vals
}

// Plan resolves the recipe for the given facts and (already resolved)
// inputs. The expression env is facts + `inputs` + `install_dir`, and
// `binary` once the binary template is resolved. A failing requirement is
// not an error: it is reported in Plan.Unmet so the UI can show its fix.
func (r *Recipe) Plan(facts expr.Env, inputs map[string]any, installDir string) (*Plan, error) {
	env := copyEnv(facts)
	if inputs == nil {
		inputs = map[string]any{}
	}
	env["inputs"] = inputs
	env["install_dir"] = installDir
	pl := &Plan{Inputs: inputs}
	ws := &warnSet{}

	for i, req := range r.Requires {
		ok, err := evalWhen(req.Check, env)
		if err != nil {
			return nil, &ParseError{Line: req.Line, Field: fmt.Sprintf("requires[%d].check", i), Message: err.Error()}
		}
		if ok {
			continue
		}
		fix, err := expr.Interpolate(req.Fix, env)
		if err != nil {
			fix = req.Fix // an unresolvable hint must not hide the unmet requirement
		}
		pl.Unmet = append(pl.Unmet, Requirement{Check: req.Check, Fix: fix, Line: req.Line})
	}

	for i, s := range r.Source {
		ok, err := evalWhen(s.When, env)
		if err != nil {
			return nil, fmt.Errorf("source[%d].when: %w", i, err)
		}
		if !ok {
			continue
		}
		rs, err := resolveSource(s, env, ws)
		if err != nil {
			return nil, fmt.Errorf("source[%d]: %w", i, err)
		}
		pl.Source = rs
		break
	}

	if r.Binary != "" {
		b, err := expr.Interpolate(r.Binary, env)
		if err != nil {
			return nil, fmt.Errorf("binary: %w", err)
		}
		pl.Binary = b
	}
	env["binary"] = pl.Binary

	var err error
	if pl.Install, err = resolveSteps(r.Install, "install", env, ws); err != nil {
		return nil, err
	}
	if r.Update != nil {
		pl.Pull = r.Update.Pull
		if r.Update.Reuse == "install" {
			pl.Update = append(pl.Update, pl.Install...)
		}
		extra, err := resolveSteps(r.Update.Steps, "update.steps", env, ws)
		if err != nil {
			return nil, err
		}
		pl.Update = append(pl.Update, extra...)
	}
	if r.Launch.Health.HTTP != "" {
		if u, err := expr.Interpolate(r.Launch.Health.HTTP, env); err == nil {
			if h := hostOf(u); h != "" && !isLoopbackHost(h) {
				ws.add("health check calls non-local host %s", h)
			}
		}
	}
	if r.Mount != nil && r.Mount.Upstream != "" {
		if u, err := expr.Interpolate(r.Mount.Upstream, env); err == nil {
			if h := hostOf(u); h != "" && !isLoopbackHost(h) {
				ws.add("mount proxies to non-local host %s", h)
			}
		}
	}
	pl.Warnings = ws.list
	return pl, nil
}

func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

type warnSet struct {
	list []string
	seen map[string]bool
}

func (w *warnSet) add(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	if w.seen == nil {
		w.seen = map[string]bool{}
	}
	if !w.seen[s] {
		w.seen[s] = true
		w.list = append(w.list, s)
	}
}

func resolveSource(s Source, env expr.Env, ws *warnSet) (*Source, error) {
	out := &Source{When: s.When}
	if g := s.Git; g != nil {
		repo, err := expr.Interpolate(g.Repo, env)
		if err != nil {
			return nil, fmt.Errorf("git.repo: %w", err)
		}
		ref, err := expr.Interpolate(g.Ref, env)
		if err != nil {
			return nil, fmt.Errorf("git.ref: %w", err)
		}
		out.Git = &GitSource{Repo: repo, Ref: ref}
		if h := hostOf(repo); h != "github.com" {
			ws.add("downloads source from %s", hostLabel(h, repo))
		}
	}
	if rl := s.Release; rl != nil {
		gh, err := expr.Interpolate(rl.GitHub, env)
		if err != nil {
			return nil, fmt.Errorf("release.github: %w", err)
		}
		tag, err := expr.Interpolate(rl.Tag, env)
		if err != nil {
			return nil, fmt.Errorf("release.tag: %w", err)
		}
		v, err := expr.Value(rl.Asset, env)
		if err != nil {
			return nil, fmt.Errorf("release.asset: %w", err)
		}
		var assets []string
		switch a := v.(type) {
		case string:
			assets = []string{a}
		case []any:
			for _, x := range a {
				s, ok := x.(string)
				if !ok {
					return nil, fmt.Errorf("release.asset: list must contain strings, got %T", x)
				}
				assets = append(assets, s)
			}
		case []string:
			assets = a
		default:
			return nil, fmt.Errorf("release.asset: want a string or list of strings, got %T", v)
		}
		out.Release = &ReleaseSource{GitHub: gh, Tag: tag, Asset: strings.Join(assets, " "), Assets: assets}
		for _, asset := range assets {
			if strings.Contains(asset, "://") {
				if h := hostOf(asset); h != "github.com" {
					ws.add("downloads release asset from %s", hostLabel(h, asset))
				}
			}
		}
	}
	return out, nil
}

func hostLabel(h, raw string) string {
	if h == "" {
		return fmt.Sprintf("an unknown host (%q)", raw)
	}
	return h
}

// hostOf extracts the lowercase host of a URL or scp-style git address
// (git@host:owner/repo); "" if none can be found.
func hostOf(raw string) string {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		return strings.ToLower(u.Hostname())
	}
	if at := strings.IndexByte(raw, '@'); at >= 0 {
		rest := raw[at+1:]
		if c := strings.IndexByte(rest, ':'); c > 0 {
			return strings.ToLower(rest[:c])
		}
	}
	return ""
}

func resolveSteps(steps []Step, field string, env expr.Env, ws *warnSet) ([]ResolvedStep, error) {
	var out []ResolvedStep
	for i, st := range steps {
		f := fmt.Sprintf("%s[%d]", field, i)
		ok, err := evalWhen(st.When, env)
		if err != nil {
			return nil, fmt.Errorf("%s.when: %w", f, err)
		}
		if !ok {
			continue
		}
		argv, err := resolveArgs(st.Run, env)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): run: %w", f, st.Name, err)
		}
		if len(argv) == 0 {
			return nil, fmt.Errorf("%s (%s): run resolved to no arguments", f, st.Name)
		}
		rs := ResolvedStep{Name: st.Name, Argv: argv, Shell: st.Shell}
		if st.Shell {
			rs.Argv = []string{strings.Join(argv, " ")}
			ws.add("step %q uses shell", st.Name)
		}
		if st.Progress != nil {
			rs.Progress = st.Progress.Regex
		}
		if rs.Dir, err = expr.Interpolate(st.Dir, env); err != nil {
			return nil, fmt.Errorf("%s (%s): dir: %w", f, st.Name, err)
		}
		if rs.Dir == "" {
			rs.Dir = "."
		}
		if rs.Env, err = resolveEnv(st.Env, env); err != nil {
			return nil, fmt.Errorf("%s (%s): env: %w", f, st.Name, err)
		}
		if usesSudo(rs) {
			ws.add("step %q uses sudo", st.Name)
		}
		out = append(out, rs)
	}
	return out, nil
}

func isElevatedCmd(tok string) bool {
	base := strings.ToLower(tok)
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	switch strings.TrimSuffix(base, ".exe") {
	case "sudo", "doas", "pkexec", "su", "runas":
		return true
	}
	return false
}

func usesSudo(s ResolvedStep) bool {
	for _, a := range s.Argv {
		if isElevatedCmd(a) {
			return true
		}
		for _, w := range strings.FieldsFunc(a, func(r rune) bool { return strings.ContainsRune(" \t\r\n;&|()`$", r) }) {
			if isElevatedCmd(w) {
				return true
			}
		}
	}
	return false
}

// resolveArgs applies arg-level `when` and interpolates every value.
func resolveArgs(args []Arg, env expr.Env) ([]string, error) {
	var out []string
	for i, a := range args {
		ok, err := evalWhen(a.When, env)
		if err != nil {
			return nil, fmt.Errorf("[%d].when: %w", i, err)
		}
		if !ok {
			continue
		}
		for _, v := range a.Values {
			s, err := expr.Interpolate(v, env)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func resolveEnv(m map[string]string, env expr.Env) (map[string]string, error) {
	if len(m) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		s, err := expr.Interpolate(v, env)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = s
	}
	return out, nil
}

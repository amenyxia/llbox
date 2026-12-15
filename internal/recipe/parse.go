package recipe

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/expr"
)

const (
	maxRecipeBytes = 1 << 20
	maxErrors      = 25
	defaultReady   = 10 * time.Minute
	defaultGrace   = 10 * time.Second
)

var (
	idRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	inputNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	repoRe      = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	yamlLineRe  = regexp.MustCompile(`line (\d+)`)

	inputTypes = map[string]bool{"choice": true, "bool": true, "number": true, "text": true, "path": true, "devices": true, "secret": true}
	styles     = map[string]bool{"gnu": true, "single-dash": true, "equals": true}
)

// Parse decodes and validates a recipe. Unknown fields, bad types, invalid
// ids/kinds/styles and templates that do not compile are all rejected, with
// line numbers. When several problems exist they are joined (errors.Join) and
// every element is a *ParseError.
func Parse(data []byte) (*Recipe, error) {
	if len(data) > maxRecipeBytes {
		return nil, &ParseError{Message: fmt.Sprintf("recipe too large (%d bytes, max %d)", len(data), maxRecipeBytes)}
	}
	var doc yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&doc); err != nil {
		if errors.Is(err, errEOF) {
			return nil, &ParseError{Message: "empty recipe"}
		}
		return nil, yamlSyntaxError(err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, &ParseError{Message: "empty recipe"}
	}
	p := &parser{}
	if bad := findAlias(&doc); bad != nil {
		p.add(bad, "", "YAML anchors, aliases and merge keys are not supported")
		return nil, p.err()
	}
	r := &Recipe{Raw: append([]byte(nil), data...)}
	p.recipe(doc.Content[0], r)
	if err := p.err(); err != nil {
		return nil, err
	}
	return r, nil
}

func yamlSyntaxError(err error) error {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	pe := &ParseError{Message: msg}
	if m := yamlLineRe.FindStringSubmatch(msg); m != nil {
		pe.Line, _ = strconv.Atoi(m[1])
		msg = strings.TrimSpace(strings.Replace(msg, m[0]+":", "", 1))
		pe.Message = msg
	}
	return pe
}

func findAlias(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return n
	}
	for _, c := range n.Content {
		if b := findAlias(c); b != nil {
			return b
		}
	}
	return nil
}

type parser struct {
	errs []error
	n    int
}

func (p *parser) add(n *yaml.Node, field, format string, a ...any) {
	p.n++
	if p.n > maxErrors {
		return
	}
	line, col := 0, 0
	if n != nil {
		line, col = n.Line, n.Column
	}
	p.errs = append(p.errs, &ParseError{Line: line, Column: col, Field: field, Message: fmt.Sprintf(format, a...)})
}

func (p *parser) err() error {
	switch len(p.errs) {
	case 0:
		return nil
	case 1:
		return p.errs[0]
	}
	if p.n > maxErrors {
		p.errs = append(p.errs, &ParseError{Message: fmt.Sprintf("... and %d more errors", p.n-maxErrors)})
	}
	return errors.Join(p.errs...)
}

type pair struct {
	key  string
	knd  *yaml.Node
	val  *yaml.Node
	seen bool
}

// mapping validates n as a mapping with only the allowed keys and returns
// its pairs in order.
func (p *parser) mapping(n *yaml.Node, field string, allowed ...string) ([]pair, bool) {
	if n.Kind != yaml.MappingNode {
		p.add(n, field, "expected a mapping, got %s", kindName(n))
		return nil, false
	}
	ok := true
	seen := map[string]bool{}
	var out []pair
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			p.add(k, field, "mapping keys must be plain strings")
			ok = false
			continue
		}
		if seen[k.Value] {
			p.add(k, join(field, k.Value), "duplicate key")
			ok = false
			continue
		}
		seen[k.Value] = true
		if allowed != nil {
			found := false
			for _, a := range allowed {
				if a == k.Value {
					found = true
					break
				}
			}
			if !found {
				p.add(k, join(field, k.Value), "unknown field (allowed: %s)", strings.Join(allowed, ", "))
				ok = false
				continue
			}
		}
		out = append(out, pair{key: k.Value, knd: k, val: v})
	}
	return out, ok
}

func join(field, key string) string {
	if field == "" {
		return key
	}
	return field + "." + key
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a scalar"
	}
	return "an unsupported node"
}

// scalar returns the text of a scalar node; null becomes "".
func (p *parser) scalar(n *yaml.Node, field string) (string, bool) {
	if n.Kind != yaml.ScalarNode {
		p.add(n, field, "expected a string, got %s", kindName(n))
		return "", false
	}
	if n.ShortTag() == "!!null" {
		return "", true
	}
	return n.Value, true
}

// tmpl is scalar plus a compile check of every embedded template.
func (p *parser) tmpl(n *yaml.Node, field string) string {
	s, ok := p.scalar(n, field)
	if !ok {
		return ""
	}
	if err := expr.Validate(s); err != nil {
		p.add(n, field, "%v", err)
	}
	return s
}

func (p *parser) boolean(n *yaml.Node, field string) bool {
	var b bool
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!bool" || n.Decode(&b) != nil {
		p.add(n, field, "expected true or false")
		return false
	}
	return b
}

func (p *parser) float(n *yaml.Node, field string) *float64 {
	var f float64
	if n.Kind != yaml.ScalarNode || (n.ShortTag() != "!!int" && n.ShortTag() != "!!float") || n.Decode(&f) != nil {
		p.add(n, field, "expected a number")
		return nil
	}
	return &f
}

func (p *parser) duration(n *yaml.Node, field string, def time.Duration) time.Duration {
	s, ok := p.scalar(n, field)
	if !ok {
		return def
	}
	if n.ShortTag() == "!!int" { // bare number = seconds
		if v, err := strconv.Atoi(s); err == nil && v >= 0 {
			return time.Duration(v) * time.Second
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		p.add(n, field, "invalid duration %q (use e.g. 10s, 5m)", s)
		return def
	}
	return d
}

func (p *parser) strMap(n *yaml.Node, field string) map[string]string {
	pairs, ok := p.mapping(n, field)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(pairs))
	for _, pr := range pairs {
		out[pr.key] = p.tmpl(pr.val, join(field, pr.key))
	}
	return out
}

func (p *parser) recipe(n *yaml.Node, r *Recipe) {
	pairs, _ := p.mapping(n, "", "recipe", "id", "name", "version", "kind", "description", "homepage",
		"inputs", "requires", "source", "install", "update", "binary", "launch", "params",
		"lifecycle", "actions", "panels", "provides", "mount", "metrics", "config_files")
	have := map[string]bool{}
	for _, pr := range pairs {
		have[pr.key] = true
		v := pr.val
		switch pr.key {
		case "recipe":
			f := p.float(v, "recipe")
			if f == nil || *f != 1 {
				p.add(v, "recipe", "unsupported recipe format (must be 1)")
			} else {
				r.Format = 1
			}
		case "id":
			var ok bool
			r.ID, ok = p.scalar(v, "id")
			if ok && !idRe.MatchString(r.ID) {
				p.add(v, "id", "invalid id %q (must match %s)", r.ID, idRe)
			}
		case "name":
			r.Name, _ = p.scalar(v, "name")
		case "version":
			r.Version, _ = p.scalar(v, "version")
		case "kind":
			var ok bool
			r.Kind, ok = p.scalar(v, "kind")
			if ok && r.Kind != "runner" && r.Kind != "service" {
				p.add(v, "kind", "invalid kind %q (must be runner or service)", r.Kind)
			}
		case "description":
			r.Description, _ = p.scalar(v, "description")
		case "homepage":
			r.Homepage, _ = p.scalar(v, "homepage")
			if r.Homepage != "" {
				u, err := url.Parse(r.Homepage)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					p.add(v, "homepage", "must be an http:// or https:// URL")
				}
			}
		case "inputs":
			r.Inputs = p.inputs(v)
		case "requires":
			r.Requires = p.requires(v)
		case "source":
			r.Source = p.sources(v)
		case "install":
			r.Install = p.steps(v, "install")
		case "update":
			r.Update = p.update(v)
		case "binary":
			r.Binary = p.tmpl(v, "binary")
		case "launch":
			r.Launch = p.launch(v)
		case "params":
			r.Params = p.paramsSpec(v)
		case "lifecycle":
			r.Lifecycle = p.lifecycle(v)
		case "actions":
			r.Actions = *v
		case "panels":
			r.Panels = *v
		case "provides":
			r.Provides = p.provides(v)
		case "mount":
			r.Mount = p.mount(v)
		case "metrics":
			r.Metrics = *v
		case "config_files":
			r.ConfigFiles = p.configFiles(v)
		}
	}
	for _, req := range []string{"recipe", "id", "kind"} {
		if !have[req] {
			p.add(n, req, "required field is missing")
		}
	}
	if !have["launch"] {
		p.add(n, "launch", "required field is missing")
	} else if len(r.Launch.Run) == 0 && !p.hasLaunchErr() {
		p.add(n, "launch.run", "required field is missing")
	}
	if !have["lifecycle"] {
		r.Lifecycle = Lifecycle{Prefer: "stop", Stop: StopSpec{Signal: "TERM", Grace: defaultGrace}}
	}
	if r.Name == "" {
		r.Name = r.ID
	}
}

// hasLaunchErr avoids a redundant "launch.run missing" after launch errors.
func (p *parser) hasLaunchErr() bool {
	for _, e := range p.errs {
		if pe, ok := e.(*ParseError); ok && strings.HasPrefix(pe.Field, "launch") {
			return true
		}
	}
	return false
}

func (p *parser) inputs(n *yaml.Node) []Input {
	pairs, ok := p.mapping(n, "inputs")
	if !ok {
		return nil
	}
	var out []Input
	for _, pr := range pairs {
		field := "inputs." + pr.key
		if !inputNameRe.MatchString(pr.key) {
			p.add(pr.knd, field, "invalid input name %q", pr.key)
			continue
		}
		out = append(out, p.input(pr.key, pr.val, field))
	}
	return out
}

func (p *parser) input(name string, n *yaml.Node, field string) Input {
	in := Input{Name: name, Line: n.Line}
	pairs, _ := p.mapping(n, field, "type", "label", "help", "default", "options", "min", "max", "step", "advanced", "when")
	hasType := false
	var optNode *yaml.Node
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "type":
			in.Type, _ = p.scalar(pr.val, f)
			hasType = true
			if !inputTypes[in.Type] {
				p.add(pr.val, f, "invalid input type %q (choice, bool, number, text, path, devices, secret)", in.Type)
			}
		case "label":
			in.Label = p.tmpl(pr.val, f)
		case "help":
			in.Help = p.tmpl(pr.val, f)
		case "default":
			if pr.val.Kind == yaml.ScalarNode && pr.val.ShortTag() == "!!str" {
				in.Default = p.tmpl(pr.val, f)
			} else if pr.val.Kind == yaml.ScalarNode && pr.val.ShortTag() == "!!null" {
				in.Default = nil
			} else {
				var v any
				if err := pr.val.Decode(&v); err != nil {
					p.add(pr.val, f, "invalid default: %v", err)
				}
				in.Default = v
			}
		case "options":
			optNode = pr.val
		case "min":
			in.Min = p.float(pr.val, f)
		case "max":
			in.Max = p.float(pr.val, f)
		case "step":
			in.Step = p.float(pr.val, f)
		case "advanced":
			in.Advanced = p.boolean(pr.val, f)
		case "when":
			in.When = p.tmpl(pr.val, f)
		}
	}
	if !hasType {
		p.add(n, field+".type", "required field is missing")
	}
	if in.Type == "choice" {
		if optNode == nil {
			p.add(n, field+".options", "choice inputs need options")
		} else {
			in.Options = p.options(optNode, field+".options")
		}
	} else if optNode != nil {
		p.add(optNode, field+".options", "options are only valid for choice inputs")
	}
	if in.Min != nil && in.Max != nil && *in.Min > *in.Max {
		p.add(n, field, "min is greater than max")
	}
	return in
}

func (p *parser) options(n *yaml.Node, field string) []Option {
	if n.Kind != yaml.SequenceNode {
		p.add(n, field, "expected a list of options")
		return nil
	}
	if len(n.Content) == 0 {
		p.add(n, field, "choice inputs need at least one option")
	}
	var out []Option
	for i, on := range n.Content {
		f := fmt.Sprintf("%s[%d]", field, i)
		if on.Kind == yaml.ScalarNode {
			var v any
			_ = on.Decode(&v)
			out = append(out, Option{Value: v, Label: on.Value})
			continue
		}
		pairs, ok := p.mapping(on, f, "value", "label", "when")
		if !ok {
			continue
		}
		var o Option
		hasValue := false
		for _, pr := range pairs {
			switch pr.key {
			case "value":
				if pr.val.Kind != yaml.ScalarNode {
					p.add(pr.val, f+".value", "option value must be a scalar")
					break
				}
				hasValue = true
				_ = pr.val.Decode(&o.Value)
			case "label":
				o.Label = p.tmpl(pr.val, f+".label")
			case "when":
				o.When = p.tmpl(pr.val, f+".when")
			}
		}
		if !hasValue {
			p.add(on, f+".value", "required field is missing")
			continue
		}
		if o.Label == "" {
			o.Label = fmt.Sprint(o.Value)
		}
		out = append(out, o)
	}
	return out
}

func (p *parser) requires(n *yaml.Node) []Requirement {
	if n.Kind != yaml.SequenceNode {
		p.add(n, "requires", "expected a list")
		return nil
	}
	var out []Requirement
	for i, rn := range n.Content {
		f := fmt.Sprintf("requires[%d]", i)
		pairs, ok := p.mapping(rn, f, "check", "fix")
		if !ok {
			continue
		}
		req := Requirement{Line: rn.Line}
		has := false
		for _, pr := range pairs {
			switch pr.key {
			case "check":
				req.Check = p.tmpl(pr.val, f+".check")
				has = true
			case "fix":
				req.Fix = p.tmpl(pr.val, f+".fix")
			}
		}
		if !has {
			p.add(rn, f+".check", "required field is missing")
		}
		out = append(out, req)
	}
	return out
}

func (p *parser) sources(n *yaml.Node) []Source {
	if n.Kind != yaml.SequenceNode {
		p.add(n, "source", "expected a list")
		return nil
	}
	var out []Source
	for i, sn := range n.Content {
		f := fmt.Sprintf("source[%d]", i)
		pairs, ok := p.mapping(sn, f, "when", "git", "release")
		if !ok {
			continue
		}
		var s Source
		for _, pr := range pairs {
			switch pr.key {
			case "when":
				s.When = p.tmpl(pr.val, f+".when")
			case "git":
				gp, ok := p.mapping(pr.val, f+".git", "repo", "ref")
				if !ok {
					continue
				}
				g := &GitSource{}
				for _, q := range gp {
					v := p.tmpl(q.val, f+".git."+q.key)
					if q.key == "repo" {
						g.Repo = v
					} else {
						g.Ref = v
					}
				}
				if g.Repo == "" {
					p.add(pr.val, f+".git.repo", "required field is missing")
				}
				s.Git = g
			case "release":
				rp, ok := p.mapping(pr.val, f+".release", "github", "tag", "asset")
				if !ok {
					continue
				}
				rs := &ReleaseSource{}
				for _, q := range rp {
					v := p.tmpl(q.val, f+".release."+q.key)
					switch q.key {
					case "github":
						rs.GitHub = v
					case "tag":
						rs.Tag = v
					case "asset":
						rs.Asset = v
					}
				}
				if rs.GitHub == "" {
					p.add(pr.val, f+".release.github", "required field is missing")
				} else if !expr.HasTemplate(rs.GitHub) && !repoRe.MatchString(rs.GitHub) {
					p.add(pr.val, f+".release.github", "expected owner/repo, got %q", rs.GitHub)
				}
				s.Release = rs
			}
		}
		if (s.Git == nil) == (s.Release == nil) {
			p.add(sn, f, "exactly one of git or release is required")
		}
		out = append(out, s)
	}
	return out
}

func (p *parser) steps(n *yaml.Node, field string) []Step {
	if n.Kind != yaml.SequenceNode {
		p.add(n, field, "expected a list of steps")
		return nil
	}
	var out []Step
	for i, sn := range n.Content {
		out = append(out, p.step(sn, fmt.Sprintf("%s[%d]", field, i), i))
	}
	return out
}

func (p *parser) step(n *yaml.Node, field string, idx int) Step {
	st := Step{Dir: "."}
	pairs, _ := p.mapping(n, field, "name", "when", "run", "shell", "env", "dir", "progress")
	var runNode *yaml.Node
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "name":
			st.Name = p.tmpl(pr.val, f)
		case "when":
			st.When = p.tmpl(pr.val, f)
		case "run":
			runNode = pr.val
		case "shell":
			st.Shell = p.boolean(pr.val, f)
		case "env":
			st.Env = p.strMap(pr.val, f)
		case "dir":
			if d := p.tmpl(pr.val, f); d != "" {
				st.Dir = d
			}
		case "progress":
			pp, ok := p.mapping(pr.val, f, "regex")
			if !ok {
				break
			}
			for _, q := range pp {
				rx, _ := p.scalar(q.val, f+".regex")
				re, err := regexp.Compile(rx)
				switch {
				case err != nil:
					p.add(q.val, f+".regex", "invalid regex: %v", err)
				case re.NumSubexp() != 1:
					p.add(q.val, f+".regex", "regex must have exactly one capture group (has %d)", re.NumSubexp())
				}
				st.Progress = &Progress{Regex: rx}
			}
		}
	}
	if st.Name == "" {
		st.Name = fmt.Sprintf("step %d", idx+1)
	}
	switch {
	case runNode == nil:
		p.add(n, field+".run", "required field is missing")
	case runNode.Kind == yaml.ScalarNode && st.Shell:
		s := p.tmpl(runNode, field+".run")
		if strings.TrimSpace(s) == "" {
			p.add(runNode, field+".run", "shell script is empty")
		}
		st.Run = []Arg{{Values: []string{s}}}
	case runNode.Kind == yaml.ScalarNode:
		p.add(runNode, field+".run", "run must be a list of arguments (a single string is only allowed with shell: true)")
	default:
		st.Run = p.args(runNode, field+".run")
		if st.Shell && len(st.Run) != 1 {
			p.add(runNode, field+".run", "with shell: true, run must be a single string")
		}
		if len(st.Run) == 0 && runNode.Kind == yaml.SequenceNode {
			p.add(runNode, field+".run", "run is empty")
		}
	}
	return st
}

func (p *parser) args(n *yaml.Node, field string) []Arg {
	if n.Kind != yaml.SequenceNode {
		p.add(n, field, "expected a list of arguments, got %s", kindName(n))
		return nil
	}
	var out []Arg
	for i, an := range n.Content {
		f := fmt.Sprintf("%s[%d]", field, i)
		switch an.Kind {
		case yaml.ScalarNode:
			out = append(out, Arg{Values: []string{p.tmpl(an, f)}})
		case yaml.MappingNode:
			pairs, ok := p.mapping(an, f, "arg", "args", "when")
			if !ok {
				continue
			}
			var a Arg
			hasArg, hasArgs := false, false
			for _, pr := range pairs {
				switch pr.key {
				case "arg":
					hasArg = true
					a.Values = append(a.Values, p.tmpl(pr.val, f+".arg"))
				case "args":
					hasArgs = true
					if pr.val.Kind != yaml.SequenceNode {
						p.add(pr.val, f+".args", "expected a list")
						break
					}
					for j, vn := range pr.val.Content {
						a.Values = append(a.Values, p.tmpl(vn, fmt.Sprintf("%s.args[%d]", f, j)))
					}
				case "when":
					a.When = p.tmpl(pr.val, f+".when")
				}
			}
			if hasArg == hasArgs {
				p.add(an, f, "exactly one of arg or args is required")
				continue
			}
			out = append(out, a)
		default:
			p.add(an, f, "argument must be a string or {arg|args, when}")
		}
	}
	return out
}

func (p *parser) update(n *yaml.Node) *Update {
	pairs, ok := p.mapping(n, "update", "reuse", "pull", "steps")
	if !ok {
		return nil
	}
	u := &Update{}
	for _, pr := range pairs {
		f := "update." + pr.key
		switch pr.key {
		case "reuse":
			u.Reuse, _ = p.scalar(pr.val, f)
			if u.Reuse != "" && u.Reuse != "install" {
				p.add(pr.val, f, "invalid reuse %q (only \"install\")", u.Reuse)
			}
		case "pull":
			u.Pull = p.boolean(pr.val, f)
		case "steps":
			u.Steps = p.steps(pr.val, f)
		}
	}
	return u
}

func (p *parser) launch(n *yaml.Node) Launch {
	l := Launch{ReadyTimeout: defaultReady, Health: Health{Expect: 200}, Params: ParamStyle{Style: "gnu"}}
	pairs, _ := p.mapping(n, "launch", "run", "env", "params", "health", "ready_timeout")
	for _, pr := range pairs {
		f := "launch." + pr.key
		switch pr.key {
		case "run":
			l.Run = p.args(pr.val, f)
			if len(l.Run) == 0 && pr.val.Kind == yaml.SequenceNode {
				p.add(pr.val, f, "run is empty")
			}
		case "env":
			l.Env = p.strMap(pr.val, f)
		case "params":
			pp, ok := p.mapping(pr.val, f, "style", "rename", "positional")
			if !ok {
				break
			}
			for _, q := range pp {
				qf := f + "." + q.key
				switch q.key {
				case "style":
					s, _ := p.scalar(q.val, qf)
					if !styles[s] {
						p.add(q.val, qf, "invalid style %q (gnu, single-dash, equals)", s)
					} else {
						l.Params.Style = s
					}
				case "rename":
					l.Params.Rename = map[string]string{}
					rp, ok := p.mapping(q.val, qf)
					if !ok {
						break
					}
					for _, r := range rp {
						s, _ := p.scalar(r.val, qf+"."+r.key)
						if s == "" {
							p.add(r.val, qf+"."+r.key, "rename target is empty")
						}
						l.Params.Rename[r.key] = s
					}
				case "positional":
					if q.val.Kind != yaml.SequenceNode {
						p.add(q.val, qf, "expected a list of keys")
						break
					}
					for j, kn := range q.val.Content {
						s, _ := p.scalar(kn, fmt.Sprintf("%s[%d]", qf, j))
						l.Params.Positional = append(l.Params.Positional, s)
					}
				}
			}
		case "health":
			hp, ok := p.mapping(pr.val, f, "http", "expect")
			if !ok {
				break
			}
			for _, q := range hp {
				switch q.key {
				case "http":
					l.Health.HTTP = p.tmpl(q.val, f+".http")
				case "expect":
					if v := p.float(q.val, f+".expect"); v != nil {
						if *v < 100 || *v > 599 || *v != float64(int(*v)) {
							p.add(q.val, f+".expect", "expected an HTTP status code")
						} else {
							l.Health.Expect = int(*v)
						}
					}
				}
			}
		case "ready_timeout":
			l.ReadyTimeout = p.duration(pr.val, f, defaultReady)
		}
	}
	return l
}

func (p *parser) paramsSpec(n *yaml.Node) *ParamsSpec {
	pairs, ok := p.mapping(n, "params", "catalog", "discover")
	if !ok {
		return nil
	}
	ps := &ParamsSpec{}
	for _, pr := range pairs {
		switch pr.key {
		case "catalog":
			ps.Catalog = p.tmpl(pr.val, "params.catalog")
		case "discover":
			ps.Discover = p.args(pr.val, "params.discover")
		}
	}
	return ps
}

func (p *parser) lifecycle(n *yaml.Node) Lifecycle {
	lc := Lifecycle{Prefer: "stop", Stop: StopSpec{Signal: "TERM", Grace: defaultGrace}}
	pairs, _ := p.mapping(n, "lifecycle", "mode", "prefer", "multi_model", "load", "unload", "free", "cleanup", "stop")
	for _, pr := range pairs {
		f := "lifecycle." + pr.key
		switch pr.key {
		case "mode":
			s, _ := p.scalar(pr.val, f)
			if s != "per_model" && s != "shared" {
				p.add(pr.val, f, "invalid mode %q (per_model or shared)", s)
			} else {
				lc.Mode = s
			}
		case "prefer":
			s, _ := p.scalar(pr.val, f)
			if s != "free" && s != "stop" {
				p.add(pr.val, f, "invalid prefer %q (free or stop)", s)
			} else {
				lc.Prefer = s
			}
		case "multi_model":
			lc.MultiModel = p.boolean(pr.val, f)
		case "load":
			lc.Load = *pr.val
		case "unload":
			lc.Unload = *pr.val
		case "free":
			lc.Free = *pr.val
		case "cleanup":
			lc.Cleanup = *pr.val
		case "stop":
			sp, ok := p.mapping(pr.val, f, "signal", "grace")
			if !ok {
				break
			}
			for _, q := range sp {
				switch q.key {
				case "signal":
					s, _ := p.scalar(q.val, f+".signal")
					s = strings.TrimPrefix(strings.ToUpper(s), "SIG")
					if s != "TERM" && s != "INT" && s != "KILL" {
						p.add(q.val, f+".signal", "invalid signal %q (TERM, INT, KILL)", s)
					} else {
						lc.Stop.Signal = s
					}
				case "grace":
					lc.Stop.Grace = p.duration(q.val, f+".grace", defaultGrace)
				}
			}
		}
	}
	return lc
}

var mountPathRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (p *parser) provides(n *yaml.Node) []Provide {
	if n.Kind != yaml.SequenceNode {
		p.add(n, "provides", "expected a list")
		return nil
	}
	var out []Provide
	seen := map[string]bool{}
	for i, item := range n.Content {
		f := fmt.Sprintf("provides[%d]", i)
		pairs, _ := p.mapping(item, f, "protocol", "features")
		var pr Provide
		for _, kv := range pairs {
			switch kv.key {
			case "protocol":
				pr.Protocol, _ = p.scalar(kv.val, f+".protocol")
			case "features":
				if kv.val.Kind != yaml.SequenceNode {
					p.add(kv.val, f+".features", "expected a list")
					continue
				}
				for _, fe := range kv.val.Content {
					s, _ := p.scalar(fe, f+".features")
					pr.Features = append(pr.Features, s)
				}
			}
		}
		switch pr.Protocol {
		case "openai", "anthropic":
		default:
			p.add(item, f+".protocol", "must be openai or anthropic")
		}
		if seen[pr.Protocol] {
			p.add(item, f+".protocol", "listed twice")
		}
		seen[pr.Protocol] = true
		out = append(out, pr)
	}
	return out
}

func (p *parser) mount(n *yaml.Node) *Mount {
	pairs, ok := p.mapping(n, "mount", "path", "upstream", "websocket", "ui")
	if !ok {
		return nil
	}
	m := &Mount{UI: "prefix", Upstream: "http://127.0.0.1:${{ port }}"}
	for _, kv := range pairs {
		switch kv.key {
		case "path":
			m.Path, _ = p.scalar(kv.val, "mount.path")
			if !mountPathRe.MatchString(m.Path) || ReservedMounts[m.Path] {
				p.add(kv.val, "mount.path", "must be lowercase letters, digits and '-', and not one of v1, anthropic, s, mcp, _llbox, health")
			}
		case "upstream":
			m.Upstream = p.tmpl(kv.val, "mount.upstream")
		case "websocket":
			m.WebSocket = p.boolean(kv.val, "mount.websocket")
		case "ui":
			m.UI, _ = p.scalar(kv.val, "mount.ui")
			switch m.UI {
			case "prefix", "subdomain", "none":
			default:
				p.add(kv.val, "mount.ui", "must be prefix, subdomain or none")
			}
		}
	}
	if m.Path == "" {
		p.add(n, "mount.path", "required field is missing")
	}
	return m
}

func (p *parser) configFiles(n *yaml.Node) []ConfigFile {
	if n.Kind != yaml.SequenceNode {
		p.add(n, "config_files", "expected a list")
		return nil
	}
	var out []ConfigFile
	for i, item := range n.Content {
		f := fmt.Sprintf("config_files[%d]", i)
		pairs, ok := p.mapping(item, f, "label", "path")
		if !ok {
			continue
		}
		var cf ConfigFile
		var labelNode, pathNode *yaml.Node
		labelOK, pathOK := false, false
		for _, kv := range pairs {
			switch kv.key {
			case "label":
				labelNode = kv.val
				cf.Label, labelOK = p.scalar(kv.val, f+".label")
			case "path":
				pathNode = kv.val
				cf.Path, pathOK = p.scalar(kv.val, f+".path")
			}
		}
		if labelNode == nil {
			p.add(item, f+".label", "required field is missing")
		} else if labelOK && strings.TrimSpace(cf.Label) == "" {
			p.add(labelNode, f+".label", "label cannot be empty")
		}
		if pathNode == nil {
			p.add(item, f+".path", "required field is missing")
		} else if pathOK {
			if msg := validateConfigFilePath(cf.Path); msg != "" {
				p.add(pathNode, f+".path", "%s", msg)
			}
		}
		out = append(out, cf)
	}
	return out
}

func validateConfigFilePath(p string) string {
	if strings.TrimSpace(p) == "" {
		return "path cannot be empty"
	}
	if strings.ContainsRune(p, 0) {
		return "path contains null byte"
	}
	if !filepath.IsAbs(p) {
		norm := strings.ReplaceAll(p, "\\", "/")
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return "relative path must not contain .."
			}
		}
		if filepath.Clean(p) == "." {
			return "path must refer to a file"
		}
	}
	return ""
}

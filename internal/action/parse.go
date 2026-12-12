package action

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/expr"
)

var (
	nameRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	inputNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	builtinRe   = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

	inputTypes = map[string]bool{"number": true, "text": true, "bool": true, "choice": true, "secret": true}
	outputs    = map[string]bool{"toast": true, "log": true, "json": true, "table": true}
	methods    = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true}
	tones      = map[string]bool{"ok": true, "bad": true, "warn": true, "accent": true, "neutral": true, "": true}
	colorTones = map[string]string{
		"green":   "ok",
		"red":     "bad",
		"yellow":  "warn",
		"orange":  "warn",
		"blue":    "accent",
		"purple":  "accent",
		"gray":    "neutral",
		"grey":    "neutral",
		"neutral": "neutral",
		"ok":      "ok",
		"bad":     "bad",
		"warn":    "warn",
		"accent":  "accent",
		"":        "",
	}
)

type parser struct {
	problems []string
	n        int
}

func (p *parser) add(n *yaml.Node, field, format string, a ...any) {
	p.n++
	if p.n > maxProblems {
		return
	}
	msg := fmt.Sprintf(format, a...)
	if field != "" {
		msg = field + ": " + msg
	}
	if n != nil && n.Line > 0 {
		msg = "line " + strconv.Itoa(n.Line) + ": " + msg
	}
	p.problems = append(p.problems, msg)
}

func (p *parser) err() error {
	if p.n == 0 {
		return nil
	}
	probs := p.problems
	if p.n > maxProblems {
		probs = append(probs, fmt.Sprintf("... and %d more problems", p.n-maxProblems))
	}
	return &ParseError{Problems: probs}
}

type pair struct {
	key      string
	knd, val *yaml.Node
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a scalar"
	case yaml.AliasNode:
		return "an alias (not supported)"
	}
	return "an unsupported node"
}

func join(field, key string) string {
	if field == "" {
		return key
	}
	return field + "." + key
}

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

func (p *parser) duration(n *yaml.Node, field string, def, max time.Duration) time.Duration {
	s, ok := p.scalar(n, field)
	if !ok {
		return def
	}
	var d time.Duration
	if n.ShortTag() == "!!int" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 0 {
			p.add(n, field, "invalid duration %q", s)
			return def
		}
		d = time.Duration(v) * time.Second
	} else {
		var err error
		d, err = time.ParseDuration(s)
		if err != nil || d < 0 {
			p.add(n, field, "invalid duration %q (use e.g. 10s, 5m)", s)
			return def
		}
	}
	if d == 0 {
		return def
	}
	if d > max {
		p.add(n, field, "timeout %s exceeds the maximum %s", d, max)
		return max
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

// Parse parses a recipe's actions node (zero node → nil, nil). Strict:
// unknown keys, bad types, uncompilable templates, sequences naming unknown
// actions or forming cycles, toggles missing parts → *ParseError listing all
// problems with YAML line numbers.
func Parse(n yaml.Node) ([]Action, error) {
	if n.Kind == 0 {
		return nil, nil
	}
	root := &n
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}
	if root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" {
		return nil, nil
	}
	p := &parser{}
	pairs, _ := p.mapping(root, "")
	var list []Action
	lines := map[string]*yaml.Node{}
	for _, pr := range pairs {
		if !nameRe.MatchString(pr.key) {
			p.add(pr.knd, pr.key, "invalid action name (letters, digits, . _ -; max 64)")
			continue
		}
		lines[pr.key] = pr.knd
		list = append(list, p.action(pr.key, pr.val))
	}
	p.checkSequences(list, lines)
	if err := p.err(); err != nil {
		return nil, err
	}
	return list, nil
}

func (p *parser) action(name string, n *yaml.Node) Action {
	a := Action{Name: name, Type: "button", Output: "toast"}
	field := name
	pairs, _ := p.mapping(n, field, "label", "icon", "help", "tone", "color", "confirm", "output", "hidden", "type", "inputs",
		"http", "exec", "builtin", "sequence", "state", "on", "off")
	var stepKeys []string
	var inputsNode, stateNode, onNode, offNode *yaml.Node
	var hasTone, hasColor bool
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "label":
			a.Label = p.tmpl(pr.val, f)
		case "icon":
			a.Icon, _ = p.scalar(pr.val, f)
		case "help":
			a.Help = p.tmpl(pr.val, f)
		case "tone":
			hasTone = true
			if s, ok := p.scalar(pr.val, f); ok {
				s = strings.ToLower(strings.TrimSpace(s))
				if !tones[s] {
					p.add(pr.val, f, "invalid tone %q (ok, bad, warn, accent, neutral)", s)
				} else {
					a.Tone = s
				}
			}
		case "color":
			hasColor = true
			if s, ok := p.scalar(pr.val, f); ok {
				s = strings.ToLower(strings.TrimSpace(s))
				if mapped, ok := colorTones[s]; !ok {
					p.add(pr.val, f, "invalid color %q (green, red, yellow, orange, blue, purple, neutral)", s)
				} else if !hasTone {
					a.Tone = mapped
				}
			}
		case "confirm":
			if pr.val.Kind == yaml.ScalarNode && pr.val.ShortTag() == "!!bool" {
				if p.boolean(pr.val, f) {
					a.Confirm = "Are you sure?"
				}
			} else {
				a.Confirm = p.tmpl(pr.val, f)
			}
		case "output":
			a.Output, _ = p.scalar(pr.val, f)
			if !outputs[a.Output] {
				p.add(pr.val, f, "invalid output %q (toast, log, json, table)", a.Output)
				a.Output = "toast"
			}
		case "hidden":
			a.Hidden = p.boolean(pr.val, f)
		case "type":
			a.Type, _ = p.scalar(pr.val, f)
			if a.Type != "button" && a.Type != "toggle" {
				p.add(pr.val, f, "invalid type %q (button, toggle)", a.Type)
				a.Type = "button"
			}
		case "inputs":
			inputsNode = pr.val
		case "http", "exec", "builtin", "sequence":
			stepKeys = append(stepKeys, pr.key)
			p.stepKey(pr, f, &a.Step)
		case "state":
			stateNode = pr.val
		case "on":
			onNode = pr.val
		case "off":
			offNode = pr.val
		}
	}
	if a.Label == "" {
		p.add(n, join(field, "label"), "required field is missing")
	}
	if hasTone && hasColor {
		p.add(n, field, "use either tone or color, not both")
	}
	if inputsNode != nil {
		a.Inputs = p.inputs(inputsNode, join(field, "inputs"))
	}
	if a.Type == "toggle" {
		if len(stepKeys) > 0 {
			p.add(n, field, "toggles use state/on/off, not %s", strings.Join(stepKeys, "/"))
		}
		a.Step = Step{}
		if stateNode == nil {
			p.add(n, join(field, "state"), "required field is missing for toggles")
		} else {
			a.State = p.probe(stateNode, join(field, "state"))
		}
		if onNode == nil {
			p.add(n, join(field, "on"), "required field is missing for toggles")
		} else {
			a.On = p.step(onNode, join(field, "on"))
		}
		if offNode == nil {
			p.add(n, join(field, "off"), "required field is missing for toggles")
		} else {
			a.Off = p.step(offNode, join(field, "off"))
		}
	} else {
		for _, x := range []struct {
			n *yaml.Node
			k string
		}{{stateNode, "state"}, {onNode, "on"}, {offNode, "off"}} {
			if x.n != nil {
				p.add(x.n, join(field, x.k), "only valid for type: toggle")
			}
		}
		switch len(stepKeys) {
		case 0:
			p.add(n, field, "needs exactly one of http, exec, builtin, sequence")
		case 1:
		default:
			p.add(n, field, "needs exactly one of http, exec, builtin, sequence (found %s)", strings.Join(stepKeys, ", "))
		}
	}
	return a
}

// stepKey handles an http/exec/builtin/sequence key into st.
func (p *parser) stepKey(pr pair, f string, st *Step) {
	switch pr.key {
	case "http":
		st.HTTP = p.http(pr.val, f)
	case "exec":
		st.Exec = p.exec(pr.val, f)
	case "builtin":
		st.Builtin = p.builtin(pr.val, f)
	case "sequence":
		if pr.val.Kind != yaml.SequenceNode || len(pr.val.Content) == 0 {
			p.add(pr.val, f, "expected a non-empty list of action names")
			return
		}
		for i, c := range pr.val.Content {
			s, ok := p.scalar(c, fmt.Sprintf("%s[%d]", f, i))
			if ok {
				st.Sequence = append(st.Sequence, s)
			}
		}
	}
}

// step parses a toggle on/off step (http, exec or builtin).
func (p *parser) step(n *yaml.Node, field string) *Step {
	pairs, _ := p.mapping(n, field, "http", "exec", "builtin")
	st := &Step{}
	for _, pr := range pairs {
		p.stepKey(pr, join(field, pr.key), st)
	}
	if len(pairs) != 1 {
		p.add(n, field, "needs exactly one of http, exec, builtin")
	}
	return st
}

func (p *parser) probe(n *yaml.Node, field string) *Probe {
	pairs, _ := p.mapping(n, field, "http", "exec", "builtin", "match", "path", "equals")
	pr := &Probe{}
	steps := 0
	var equalsSet bool
	for _, x := range pairs {
		f := join(field, x.key)
		switch x.key {
		case "http", "exec", "builtin":
			steps++
			p.stepKey(x, f, &pr.Step)
			if x.key == "builtin" {
				p.add(x.val, f, "builtin cannot be used as a state probe")
			}
		case "match":
			pr.Match, _ = p.scalar(x.val, f)
			if _, err := regexp.Compile(pr.Match); err != nil {
				p.add(x.val, f, "invalid regex: %v", err)
			}
		case "path":
			pr.Path, _ = p.scalar(x.val, f)
			if _, err := parsePath(pr.Path); err != nil {
				p.add(x.val, f, "invalid path: %v", err)
			}
		case "equals":
			pr.Equals, _ = p.scalar(x.val, f)
			equalsSet = true
		}
	}
	if steps != 1 {
		p.add(n, field, "needs exactly one of http, exec")
	}
	switch {
	case pr.Match != "" && pr.Path != "":
		p.add(n, field, "use either match or path, not both")
	case pr.Match == "" && pr.Path == "":
		p.add(n, field, "needs match (regex) or path + equals")
	case pr.Path != "" && !equalsSet:
		p.add(n, field, "path needs equals")
	case pr.Match != "" && equalsSet:
		p.add(n, field, "equals only goes with path")
	}
	return pr
}

func (p *parser) http(n *yaml.Node, field string) *HTTP {
	h := &HTTP{Method: "POST", Timeout: defaultHTTPTimeout}
	pairs, _ := p.mapping(n, field, "method", "url", "headers", "json", "body", "timeout", "expect")
	hasJSON, hasBody := false, false
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "method":
			m, _ := p.scalar(pr.val, f)
			h.Method = strings.ToUpper(m)
			if !methods[h.Method] {
				p.add(pr.val, f, "invalid method %q", m)
				h.Method = "POST"
			}
		case "url":
			h.URL = p.tmpl(pr.val, f)
		case "headers":
			h.Headers = p.strMap(pr.val, f)
			for k := range h.Headers {
				if !validHeaderName(k) {
					p.add(pr.val, f, "invalid header name %q", k)
				}
			}
		case "json":
			hasJSON = true
			h.JSON = p.tree(pr.val, f, 0)
		case "body":
			hasBody = true
			h.Body = p.tmpl(pr.val, f)
		case "timeout":
			h.Timeout = p.duration(pr.val, f, defaultHTTPTimeout, maxHTTPTimeout)
		case "expect":
			if pr.val.Kind != yaml.SequenceNode || len(pr.val.Content) == 0 {
				p.add(pr.val, f, "expected a non-empty list of status codes")
				break
			}
			for i, c := range pr.val.Content {
				var v int
				if c.Kind != yaml.ScalarNode || c.ShortTag() != "!!int" || c.Decode(&v) != nil || v < 100 || v > 599 {
					p.add(c, fmt.Sprintf("%s[%d]", f, i), "expected an HTTP status code")
					continue
				}
				h.Expect = append(h.Expect, v)
			}
		}
	}
	if strings.TrimSpace(h.URL) == "" {
		p.add(n, join(field, "url"), "required field is missing")
	}
	if hasJSON && hasBody {
		p.add(n, field, "use either json or body, not both")
	}
	return h
}

func validHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

// tree converts a YAML node to plain Go values, validating string leaves as templates.
func (p *parser) tree(n *yaml.Node, field string, depth int) any {
	if depth > maxJSONDepth {
		p.add(n, field, "json nesting too deep")
		return nil
	}
	switch n.Kind {
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!null":
			return nil
		case "!!bool":
			var b bool
			_ = n.Decode(&b)
			return b
		case "!!int":
			var i int64
			if n.Decode(&i) == nil {
				return i
			}
			var f float64
			_ = n.Decode(&f)
			return f
		case "!!float":
			var f float64
			_ = n.Decode(&f)
			return f
		}
		if err := expr.Validate(n.Value); err != nil {
			p.add(n, field, "%v", err)
		}
		return n.Value
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for i, c := range n.Content {
			out = append(out, p.tree(c, fmt.Sprintf("%s[%d]", field, i), depth+1))
		}
		return out
	case yaml.MappingNode:
		pairs, _ := p.mapping(n, field)
		out := make(map[string]any, len(pairs))
		for _, pr := range pairs {
			out[pr.key] = p.tree(pr.val, join(field, pr.key), depth+1)
		}
		return out
	}
	p.add(n, field, "unsupported value (%s)", kindName(n))
	return nil
}

func (p *parser) exec(n *yaml.Node, field string) *Exec {
	e := &Exec{Timeout: defaultExecTimeout}
	if n.Kind == yaml.SequenceNode { // shorthand: exec: [argv...]
		e.Argv = p.argv(n, join(field, "argv"))
		return e
	}
	pairs, _ := p.mapping(n, field, "argv", "dir", "env", "timeout")
	hasArgv := false
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "argv":
			hasArgv = true
			e.Argv = p.argv(pr.val, f)
		case "dir":
			e.Dir = p.tmpl(pr.val, f)
		case "env":
			e.Env = p.strMap(pr.val, f)
			for k := range e.Env {
				if !envNameRe.MatchString(k) {
					p.add(pr.val, f, "invalid environment variable name %q", k)
				}
			}
		case "timeout":
			e.Timeout = p.duration(pr.val, f, defaultExecTimeout, maxExecTimeout)
		}
	}
	if !hasArgv {
		p.add(n, join(field, "argv"), "required field is missing")
	}
	return e
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (p *parser) argv(n *yaml.Node, field string) []string {
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		p.add(n, field, "expected a non-empty list (argv is never run through a shell)")
		return nil
	}
	out := make([]string, 0, len(n.Content))
	for i, c := range n.Content {
		f := fmt.Sprintf("%s[%d]", field, i)
		if c.Kind == yaml.ScalarNode && c.ShortTag() != "!!str" && c.ShortTag() != "!!null" {
			out = append(out, c.Value) // numbers/bools written bare: keep their text
			continue
		}
		out = append(out, p.tmpl(c, f))
	}
	if len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		p.add(n, field+"[0]", "the executable must not be empty")
	}
	return out
}

func (p *parser) builtin(n *yaml.Node, field string) *Builtin {
	b := &Builtin{}
	pairs, _ := p.mapping(n, field, "name", "args")
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "name":
			b.Name, _ = p.scalar(pr.val, f)
			if !builtinRe.MatchString(b.Name) {
				p.add(pr.val, f, "invalid builtin name %q", b.Name)
			}
		case "args":
			b.Args = p.strMap(pr.val, f)
		}
	}
	if b.Name == "" {
		p.add(n, join(field, "name"), "required field is missing")
	}
	return b
}

func (p *parser) inputs(n *yaml.Node, field string) []Input {
	pairs, _ := p.mapping(n, field)
	var out []Input
	for _, pr := range pairs {
		f := join(field, pr.key)
		if !inputNameRe.MatchString(pr.key) {
			p.add(pr.knd, f, "invalid input name (letters, digits, _)")
			continue
		}
		out = append(out, p.input(pr.key, pr.val, f))
	}
	return out
}

func (p *parser) input(name string, n *yaml.Node, field string) Input {
	in := Input{Name: name}
	pairs, _ := p.mapping(n, field, "type", "label", "help", "default", "options", "min", "max", "step", "required")
	hasType := false
	var optNode, defNode *yaml.Node
	for _, pr := range pairs {
		f := join(field, pr.key)
		switch pr.key {
		case "type":
			hasType = true
			in.Type, _ = p.scalar(pr.val, f)
			if !inputTypes[in.Type] {
				p.add(pr.val, f, "invalid input type %q (number, text, bool, choice, secret)", in.Type)
			}
		case "label":
			in.Label, _ = p.scalar(pr.val, f)
		case "help":
			in.Help, _ = p.scalar(pr.val, f)
		case "default":
			defNode = pr.val
			if pr.val.Kind != yaml.ScalarNode {
				p.add(pr.val, f, "default must be a scalar")
				break
			}
			if pr.val.ShortTag() != "!!null" {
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
		case "required":
			in.Required = p.boolean(pr.val, f)
		}
	}
	if !hasType {
		p.add(n, join(field, "type"), "required field is missing")
		return in
	}
	if in.Label == "" {
		in.Label = name
	}
	if in.Type == "choice" {
		if optNode == nil {
			p.add(n, join(field, "options"), "choice inputs need options")
		} else {
			in.Options = p.options(optNode, join(field, "options"))
		}
	} else if optNode != nil {
		p.add(optNode, join(field, "options"), "options are only valid for choice inputs")
	}
	if in.Min != nil && in.Max != nil && *in.Min > *in.Max {
		p.add(n, field, "min is greater than max")
	}
	if in.Step != nil && *in.Step <= 0 {
		p.add(n, join(field, "step"), "step must be positive")
	}
	if in.Default != nil && inputTypes[in.Type] {
		if v, err := coerceOne(&in, in.Default); err != nil {
			p.add(defNode, join(field, "default"), "%v", err)
		} else {
			in.Default = v
		}
	}
	return in
}

func (p *parser) options(n *yaml.Node, field string) []Option {
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		p.add(n, field, "expected a non-empty list of options")
		return nil
	}
	var out []Option
	for i, on := range n.Content {
		f := fmt.Sprintf("%s[%d]", field, i)
		if on.Kind == yaml.ScalarNode {
			var v any
			_ = on.Decode(&v)
			out = append(out, Option{Value: normNum(v), Label: on.Value})
			continue
		}
		pairs, ok := p.mapping(on, f, "value", "label")
		if !ok {
			continue
		}
		var o Option
		has := false
		for _, pr := range pairs {
			switch pr.key {
			case "value":
				if pr.val.Kind != yaml.ScalarNode {
					p.add(pr.val, f+".value", "option value must be a scalar")
					break
				}
				has = true
				_ = pr.val.Decode(&o.Value)
				o.Value = normNum(o.Value)
			case "label":
				o.Label, _ = p.scalar(pr.val, f+".label")
			}
		}
		if !has {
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

// checkSequences verifies sequence references and rejects cycles.
func (p *parser) checkSequences(list []Action, lines map[string]*yaml.Node) {
	by := map[string]*Action{}
	for i := range list {
		by[list[i].Name] = &list[i]
	}
	for i := range list {
		a := &list[i]
		for _, s := range a.Step.Sequence {
			t, ok := by[s]
			switch {
			case !ok:
				p.add(lines[a.Name], a.Name+".sequence", "unknown action %q", s)
			case t.Type == "toggle":
				p.add(lines[a.Name], a.Name+".sequence", "%q is a toggle; sequences run buttons only", s)
			}
		}
	}
	// DFS cycle detection (deterministic order).
	state := map[string]int{} // 0 new, 1 visiting, 2 done
	reported := map[string]bool{}
	var visit func(name string, path []string)
	visit = func(name string, path []string) {
		a := by[name]
		if a == nil {
			return
		}
		switch state[name] {
		case 1:
			cyc := append(append([]string{}, path...), name)
			key := cyc[len(cyc)-1]
			if !reported[key] {
				reported[key] = true
				p.add(lines[name], name, "sequence cycle: %s", strings.Join(cyc, " -> "))
			}
			return
		case 2:
			return
		}
		state[name] = 1
		for _, s := range a.Step.Sequence {
			visit(s, append(path, name))
		}
		state[name] = 2
	}
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		visit(n, nil)
	}
}

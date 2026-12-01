// Package panel parses a recipe's install-page panels (DESIGN.md section 6),
// applies the per-install overlay (order, hidden, pinned), evaluates the
// JSONPath subset used by value widgets, and stores overlays and per-widget
// key/value data.
package panel

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Widget names.
const (
	WidgetTPS          = "tps"
	WidgetPromptTester = "prompt-tester"
	WidgetLogs         = "logs"
	WidgetModels       = "models"
	WidgetGPU          = "gpu"
	WidgetQueue        = "queue"
	WidgetActionPanel  = "action-panel"
	WidgetLink         = "link"
	WidgetEmbed        = "embed"
	WidgetMarkdown     = "markdown"
	WidgetForm         = "form"
	WidgetValue        = "value"
	WidgetCustom       = "custom"
)

const (
	maxPanels       = 100
	maxProblems     = 50
	defaultInterval = 10 * time.Second
	maxInterval     = 24 * time.Hour
)

var (
	idRe        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	sizes       = []string{"normal", "wide", "full"}
	formRender  = []string{"text", "markdown", "json", "table", "image", "audio", "stat"}
	valueRender = []string{"stat", "gauge", "sparkline", "chart", "table", "badge"}
	permissions = []string{"actions", "proxy", "metrics", "logs", "storage"}
)

// extraKeys lists the widget-specific keys each widget accepts.
var extraKeys = map[string][]string{
	WidgetTPS: nil, WidgetPromptTester: nil, WidgetLogs: nil, WidgetModels: nil,
	WidgetGPU: nil, WidgetQueue: nil,
	WidgetActionPanel: {"actions"},
	WidgetLink:        {"url"},
	WidgetEmbed:       {"url"},
	WidgetMarkdown:    {"text"},
	WidgetForm:        {"action", "render"},
	WidgetValue:       {"source", "extract", "render", "interval", "unit", "min", "max"},
	WidgetCustom:      {"src", "permissions"},
}

// Panel is one install-page panel. Config holds the validated, normalised
// widget-specific keys (defaults filled in: form render "text", value render
// "stat" and interval "10s" as a Go duration string, min/max as float64,
// source/extract as nested maps, actions/permissions as []string).
type Panel struct {
	ID     string         `json:"id"`
	Widget string         `json:"widget"`
	Title  string         `json:"title,omitempty"`
	Size   string         `json:"size"`
	Config map[string]any `json:"config,omitempty"`
}

// ParseError lists every problem found, each prefixed with its YAML line.
type ParseError struct{ Problems []string }

func (e *ParseError) Error() string {
	if len(e.Problems) == 1 {
		return "panels: " + e.Problems[0]
	}
	return "panels: " + fmt.Sprint(len(e.Problems)) + " problems:\n  " + strings.Join(e.Problems, "\n  ")
}

type parser struct {
	problems []string
	extra    int
}

func (p *parser) add(n *yaml.Node, where, format string, a ...any) {
	if len(p.problems) >= maxProblems {
		p.extra++
		return
	}
	msg := fmt.Sprintf(format, a...)
	if where != "" {
		msg = where + ": " + msg
	}
	if n != nil && n.Line > 0 {
		msg = fmt.Sprintf("line %d: %s", n.Line, msg)
	}
	p.problems = append(p.problems, msg)
}

func (p *parser) err() error {
	if len(p.problems) == 0 {
		return nil
	}
	if p.extra > 0 {
		p.problems = append(p.problems, fmt.Sprintf("... and %d more problems", p.extra))
	}
	return &ParseError{Problems: p.problems}
}

func findAlias(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.AliasNode {
		return n
	}
	for _, c := range n.Content {
		if a := findAlias(c); a != nil {
			return a
		}
	}
	return nil
}

// Parse parses a recipe's panels node. A zero (or null) node yields nil, nil.
// Parsing is strict: unknown keys, bad types, bad values and duplicate ids are
// all reported together in a *ParseError with YAML line numbers.
func Parse(n yaml.Node) ([]Panel, error) {
	root := &n
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) != 1 {
			return nil, nil
		}
		root = root.Content[0]
	}
	if root.Kind == 0 || (root.Kind == yaml.ScalarNode && root.Tag == "!!null") {
		return nil, nil
	}
	p := &parser{}
	if a := findAlias(root); a != nil {
		p.add(a, "", "YAML aliases are not supported")
		return nil, p.err()
	}
	if root.Kind != yaml.SequenceNode {
		p.add(root, "", "must be a list of panels")
		return nil, p.err()
	}
	if len(root.Content) > maxPanels {
		p.add(root, "", "too many panels (max %d)", maxPanels)
		return nil, p.err()
	}
	var out []Panel
	seen := map[string]bool{}
	for i, item := range root.Content {
		pn, ok := p.panel(item, i)
		if !ok {
			continue
		}
		if seen[pn.ID] {
			p.add(item, fmt.Sprintf("panels[%d]", i), "duplicate id %q", pn.ID)
			continue
		}
		seen[pn.ID] = true
		out = append(out, pn)
	}
	if err := p.err(); err != nil {
		return nil, err
	}
	return out, nil
}

func isStr(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.Tag == "!!str" }

func isNum(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && (n.Tag == "!!int" || n.Tag == "!!float")
}

func oneOf(s string, set []string) bool {
	for _, x := range set {
		if x == s {
			return true
		}
	}
	return false
}

func (p *parser) panel(item *yaml.Node, idx int) (Panel, bool) {
	where := fmt.Sprintf("panels[%d]", idx)
	if item.Kind != yaml.MappingNode {
		p.add(item, where, "must be a mapping")
		return Panel{}, false
	}
	fields := map[string]*yaml.Node{}
	var order []string
	bad := false
	for i := 0; i+1 < len(item.Content); i += 2 {
		k, v := item.Content[i], item.Content[i+1]
		if !isStr(k) {
			p.add(k, where, "keys must be strings")
			bad = true
			continue
		}
		if _, dup := fields[k.Value]; dup {
			p.add(k, where, "duplicate key %q", k.Value)
			bad = true
			continue
		}
		fields[k.Value] = v
		order = append(order, k.Value)
	}
	pn := Panel{Size: "normal"}
	wn, ok := fields["widget"]
	switch {
	case !ok:
		p.add(item, where, "missing required key widget")
		return Panel{}, false
	case !isStr(wn):
		p.add(wn, where+".widget", "must be a string")
		return Panel{}, false
	}
	pn.Widget = wn.Value
	extras, known := extraKeys[pn.Widget]
	if !known {
		p.add(wn, where+".widget", "unknown widget %q", pn.Widget)
		return Panel{}, false
	}
	where = fmt.Sprintf("panels[%d] (%s)", idx, pn.Widget)
	pn.ID = fmt.Sprintf("%s-%d", pn.Widget, idx)
	for _, k := range order {
		v := fields[k]
		switch k {
		case "widget":
		case "id":
			if !isStr(v) || !idRe.MatchString(v.Value) {
				p.add(v, where+".id", "must be 1-64 characters of letters, digits, _ . - (starting with a letter or digit)")
				bad = true
			} else {
				pn.ID = v.Value
			}
		case "title":
			if !isStr(v) || len(v.Value) > 200 {
				p.add(v, where+".title", "must be a string of at most 200 bytes")
				bad = true
			} else {
				pn.Title = v.Value
			}
		case "size":
			if !isStr(v) || !oneOf(v.Value, sizes) {
				p.add(v, where+".size", "must be one of %s", strings.Join(sizes, ", "))
				bad = true
			} else {
				pn.Size = v.Value
			}
		default:
			if !oneOf(k, extras) {
				p.add(v, where, "unknown key %q for widget %s", k, pn.Widget)
				bad = true
			}
		}
	}
	cfg, cok := p.config(item, where, pn.Widget, fields)
	if !cok || bad {
		return Panel{}, false
	}
	if len(cfg) > 0 {
		pn.Config = cfg
	}
	return pn, true
}

func (p *parser) config(item *yaml.Node, where, widget string, f map[string]*yaml.Node) (map[string]any, bool) {
	cfg := map[string]any{}
	ok := true
	fail := func(n *yaml.Node, key, format string, a ...any) {
		p.add(n, where+"."+key, format, a...)
		ok = false
	}
	str := func(key string, required bool) (string, bool) {
		v, has := f[key]
		if !has {
			if required {
				p.add(item, where, "missing required key %s", key)
				ok = false
			}
			return "", false
		}
		if !isStr(v) || v.Value == "" {
			fail(v, key, "must be a non-empty string")
			return "", false
		}
		return v.Value, true
	}
	switch widget {
	case WidgetActionPanel:
		if v, has := f["actions"]; !has {
			p.add(item, where, "missing required key actions")
			ok = false
		} else if names, good := p.stringList(v, where+".actions"); !good {
			ok = false
		} else if len(names) == 0 {
			fail(v, "actions", "must not be empty")
		} else {
			cfg["actions"] = names
		}
	case WidgetLink, WidgetEmbed:
		if s, has := str("url", true); has {
			if err := checkURL(s); err != nil {
				fail(f["url"], "url", "%v", err)
			} else {
				cfg["url"] = s
			}
		}
	case WidgetMarkdown:
		if s, has := str("text", true); has {
			cfg["text"] = s
		}
	case WidgetForm:
		if s, has := str("action", true); has {
			cfg["action"] = s
		}
		render := "text"
		if v, has := f["render"]; has {
			if !isStr(v) || !oneOf(v.Value, formRender) {
				fail(v, "render", "must be one of %s", strings.Join(formRender, ", "))
			} else {
				render = v.Value
			}
		}
		cfg["render"] = render
	case WidgetCustom:
		if s, has := str("src", true); has {
			if err := checkSrc(s); err != nil {
				fail(f["src"], "src", "%v", err)
			} else {
				cfg["src"] = s
			}
		}
		if v, has := f["permissions"]; has {
			perms, good := p.stringList(v, where+".permissions")
			if !good {
				ok = false
			} else {
				seen := map[string]bool{}
				for _, s := range perms {
					switch {
					case !oneOf(s, permissions):
						fail(v, "permissions", "unknown permission %q (allowed: %s)", s, strings.Join(permissions, ", "))
					case seen[s]:
						fail(v, "permissions", "duplicate permission %q", s)
					}
					seen[s] = true
				}
				cfg["permissions"] = perms
			}
		}
	case WidgetValue:
		if !p.valueConfig(item, where, f, cfg) {
			ok = false
		}
	}
	return cfg, ok
}

func (p *parser) stringList(v *yaml.Node, where string) ([]string, bool) {
	if v.Kind != yaml.SequenceNode {
		p.add(v, where, "must be a list of strings")
		return nil, false
	}
	out := make([]string, 0, len(v.Content))
	good := true
	for _, e := range v.Content {
		if !isStr(e) || e.Value == "" {
			p.add(e, where, "entries must be non-empty strings")
			good = false
			continue
		}
		out = append(out, e.Value)
	}
	return out, good
}

func (p *parser) mapping(v *yaml.Node, where string, allowed ...string) (map[string]*yaml.Node, bool) {
	if v.Kind != yaml.MappingNode {
		p.add(v, where, "must be a mapping")
		return nil, false
	}
	m := map[string]*yaml.Node{}
	good := true
	for i := 0; i+1 < len(v.Content); i += 2 {
		k := v.Content[i]
		switch {
		case !isStr(k):
			p.add(k, where, "keys must be strings")
			good = false
		case !oneOf(k.Value, allowed):
			p.add(k, where, "unknown key %q", k.Value)
			good = false
		default:
			if _, dup := m[k.Value]; dup {
				p.add(k, where, "duplicate key %q", k.Value)
				good = false
			}
			m[k.Value] = v.Content[i+1]
		}
	}
	return m, good
}

func (p *parser) valueConfig(item *yaml.Node, where string, f map[string]*yaml.Node, cfg map[string]any) bool {
	ok := true
	fail := func(n *yaml.Node, key, format string, a ...any) {
		p.add(n, where+"."+key, format, a...)
		ok = false
	}
	// source
	if sv, has := f["source"]; !has {
		p.add(item, where, "missing required key source")
		ok = false
	} else if m, good := p.mapping(sv, where+".source", "http", "exec"); !good {
		ok = false
	} else if len(m) != 1 {
		fail(sv, "source", "exactly one of http or exec is required")
	} else if hv, isHTTP := m["http"]; isHTTP {
		hm, good := p.mapping(hv, where+".source.http", "path", "method")
		if !good {
			ok = false
		} else {
			pth, has := hm["path"]
			switch {
			case !has || !isStr(pth) || !strings.HasPrefix(pth.Value, "/") || strings.HasPrefix(pth.Value, "//") ||
				strings.ContainsAny(pth.Value, " \t\r\n\\") || strings.Contains(pth.Value, "://"):
				fail(hv, "source.http.path", "required, and must be a path starting with a single /")
			default:
				method := "GET"
				if mv, has := hm["method"]; has {
					if !isStr(mv) || (mv.Value != "GET" && mv.Value != "POST") {
						fail(mv, "source.http.method", "must be GET or POST")
					} else {
						method = mv.Value
					}
				}
				if ok {
					cfg["source"] = map[string]any{"http": map[string]any{"path": pth.Value, "method": method}}
				}
			}
		}
	} else {
		em, good := p.mapping(m["exec"], where+".source.exec", "argv")
		if !good {
			ok = false
		} else if av, has := em["argv"]; !has {
			fail(m["exec"], "source.exec", "missing required key argv")
		} else if argv, good := p.stringList(av, where+".source.exec.argv"); !good {
			ok = false
		} else if len(argv) == 0 {
			fail(av, "source.exec.argv", "must not be empty")
		} else {
			cfg["source"] = map[string]any{"exec": map[string]any{"argv": argv}}
		}
	}
	// extract
	if ev, has := f["extract"]; has {
		m, good := p.mapping(ev, where+".extract", "path", "regex")
		switch {
		case !good:
			ok = false
		case len(m) != 1:
			fail(ev, "extract", "exactly one of path or regex is required")
		default:
			if pv, has := m["path"]; has {
				if !isStr(pv) {
					fail(pv, "extract.path", "must be a string")
				} else if err := ValidatePath(pv.Value); err != nil {
					fail(pv, "extract.path", "%v", err)
				} else {
					cfg["extract"] = map[string]any{"path": pv.Value}
				}
			} else {
				rv := m["regex"]
				if !isStr(rv) {
					fail(rv, "extract.regex", "must be a string")
				} else if _, err := compileExtractRegex(rv.Value); err != nil {
					fail(rv, "extract.regex", "%v", strings.TrimPrefix(err.Error(), "extract: "))
				} else {
					cfg["extract"] = map[string]any{"regex": rv.Value}
				}
			}
		}
	}
	render := "stat"
	if v, has := f["render"]; has {
		if !isStr(v) || !oneOf(v.Value, valueRender) {
			fail(v, "render", "must be one of %s", strings.Join(valueRender, ", "))
		} else {
			render = v.Value
		}
	}
	cfg["render"] = render
	interval := defaultInterval
	if v, has := f["interval"]; has {
		d, err := time.ParseDuration(v.Value)
		switch {
		case !isStr(v) || err != nil:
			fail(v, "interval", "must be a duration such as 5s or 1m")
		case d < time.Second || d > maxInterval:
			fail(v, "interval", "must be between 1s and %s", maxInterval)
		default:
			interval = d
		}
	}
	cfg["interval"] = interval.String()
	if v, has := f["unit"]; has {
		if !isStr(v) || len(v.Value) > 32 {
			fail(v, "unit", "must be a string of at most 32 bytes")
		} else {
			cfg["unit"] = v.Value
		}
	}
	var lim [2]*float64
	for i, key := range []string{"min", "max"} {
		v, has := f[key]
		if !has {
			continue
		}
		var x float64
		if !isNum(v) || v.Decode(&x) != nil || x != x || x > 1e300 || x < -1e300 {
			fail(v, key, "must be a number")
			continue
		}
		cfg[key] = x
		lim[i] = &x
	}
	if lim[0] != nil && lim[1] != nil && *lim[0] >= *lim[1] {
		fail(f["max"], "max", "must be greater than min")
	}
	return ok
}

func checkURL(s string) error {
	if len(s) > 2048 {
		return fmt.Errorf("url too long")
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return fmt.Errorf("url must not contain spaces or control characters")
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("invalid url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url must be http or https")
	}
	if u.Hostname() == "" {
		return fmt.Errorf("url needs a host")
	}
	if u.User != nil {
		return fmt.Errorf("url must not contain credentials")
	}
	return nil
}

func checkSrc(s string) error {
	switch {
	case len(s) > 256:
		return fmt.Errorf("path too long")
	case strings.ContainsAny(s, "\\:?#"):
		return fmt.Errorf("must be a plain relative path (no backslashes, scheme, query or fragment)")
	case strings.HasPrefix(s, "/"):
		return fmt.Errorf("must be relative, not absolute")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("must not contain control characters")
		}
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return fmt.Errorf(`must not contain ".."`)
		}
	}
	if s == "." || path.Clean(s) != s {
		return fmt.Errorf("must be a clean relative path")
	}
	return nil
}

// ActionRefs lists the action names panels reference (form.action and
// action-panel.actions), in first-seen order without duplicates.
func ActionRefs(ps []Panel) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, pn := range ps {
		switch pn.Widget {
		case WidgetForm:
			if s, ok := pn.Config["action"].(string); ok {
				add(s)
			}
		case WidgetActionPanel:
			if l, ok := pn.Config["actions"].([]string); ok {
				for _, s := range l {
					add(s)
				}
			}
		}
	}
	return out
}

// Overlay is a user's per-install layout tweak, as panel ids.
type Overlay struct {
	Order  []string `json:"order"`
	Hidden []string `json:"hidden"`
	Pinned []string `json:"pinned"`
}

// View is a panel with its overlay flags.
type View struct {
	Panel
	Hidden bool `json:"hidden"`
	Pinned bool `json:"pinned"`
}

// Apply orders panels by o.Order (unknown ids ignored, duplicates use the
// first mention; panels missing from Order follow in recipe order) and flags
// hidden and pinned ones.
func Apply(ps []Panel, o Overlay) []View {
	byID := make(map[string]int, len(ps))
	for i, pn := range ps {
		byID[pn.ID] = i
	}
	hidden := set(o.Hidden)
	pinned := set(o.Pinned)
	used := make([]bool, len(ps))
	out := make([]View, 0, len(ps))
	emit := func(i int) {
		used[i] = true
		out = append(out, View{Panel: ps[i], Hidden: hidden[ps[i].ID], Pinned: pinned[ps[i].ID]})
	}
	for _, id := range o.Order {
		if i, ok := byID[id]; ok && !used[i] {
			emit(i)
		}
	}
	for i := range ps {
		if !used[i] {
			emit(i)
		}
	}
	return out
}

func set(l []string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, s := range l {
		m[s] = true
	}
	return m
}

// Package sched decides what to unload when something needs to load
// (DESIGN.md §7). The planner is a pure function over a snapshot so every
// decision can be shown before it happens (dry-run) and tested exhaustively;
// the Scheduler executes plans one at a time per node.
package sched

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/expr"
)

// Group modes.
const (
	ModeSwap       = "swap"       // one member loaded at a time
	ModeExclusive  = "exclusive"  // members never share the node with non-members
	ModePersistent = "persistent" // members are never evicted
	ModeShared     = "shared"     // no constraint (useful for priorities/rules)
)

// Eviction modes.
const (
	ViaFree = "free" // release memory, keep the process (falls back to stop)
	ViaStop = "stop"
)

// Bytes is a byte count that reads "24GiB", "512MB", "1.5G" or a number.
type Bytes int64

var sizeRe = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)\s*([KMGT]?)(I?)B?\s*$`)

// ParseBytes parses a human size. Both "G" and "GiB" mean 2^30: memory is
// sized in binary units and nobody means 10^9 when they type "24G" here,
// except with an explicit "GB" (decimal).
func ParseBytes(s string) (Bytes, error) {
	m := sizeRe.FindStringSubmatch(strings.ToUpper(s))
	if m == nil {
		return 0, fmt.Errorf("invalid size %q (want e.g. 24GiB, 512MiB)", s)
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	base := 1024.0
	if m[3] == "" && strings.HasSuffix(strings.ToUpper(strings.TrimSpace(s)), "B") && m[2] != "" {
		base = 1000 // "24GB"
	}
	exp := 0
	if m[2] != "" {
		exp = strings.Index("KMGT", m[2]) + 1
	}
	v := n * math.Pow(base, float64(exp))
	if v > math.MaxInt64/2 {
		return 0, fmt.Errorf("size %q too large", s)
	}
	return Bytes(v), nil
}

// UnmarshalYAML accepts a string size or an integer byte count.
func (b *Bytes) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return fmt.Errorf("line %d: size must be a string or number", n.Line)
	}
	v, err := ParseBytes(s)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*b = v
	return nil
}

// MarshalYAML writes the size in GiB/MiB.
func (b Bytes) MarshalYAML() (any, error) { return b.String(), nil }

// String renders the size compactly ("24GiB", "1.5GiB", "512MiB").
func (b Bytes) String() string {
	switch {
	case b >= 1<<30:
		return strconv.FormatFloat(float64(b)/(1<<30), 'f', -1, 64) + "GiB"
	case b >= 1<<20:
		return strconv.FormatFloat(math.Round(float64(b)/(1<<20)*10)/10, 'f', -1, 64) + "MiB"
	default:
		return strconv.FormatInt(int64(b), 10) + "B"
	}
}

// Resources maps a resource name ("gpu0", "ram") to bytes.
type Resources map[string]Bytes

// Group is a named set of targets with a mode.
type Group struct {
	Mode    string   `yaml:"mode" json:"mode"`
	Members []string `yaml:"members" json:"members"` // target patterns (see Policy)
}

// Selector picks loaded instances. Empty fields match everything.
type Selector struct {
	Group  string `yaml:"group,omitempty" json:"group,omitempty"`
	Target string `yaml:"target,omitempty" json:"target,omitempty"` // pattern
	Kind   string `yaml:"kind,omitempty" json:"kind,omitempty"`     // runner | service
}

func (s Selector) empty() bool { return s.Group == "" && s.Target == "" && s.Kind == "" }

// EvictAction is a rule's eviction.
type EvictAction struct {
	Selector `yaml:",inline"`
	Via      string `yaml:"via,omitempty" json:"via,omitempty"` // free | stop; default: the victim's preference
}

// IdleAction unloads instances unused for After.
type IdleAction struct {
	Selector `yaml:",inline"`
	After    Duration `yaml:"after" json:"after"`
	Via      string   `yaml:"via,omitempty" json:"via,omitempty"`
}

// Rule is one scheduling rule. Exactly one of Evict, Idle or MaxLoaded is
// set; When (an expression) narrows Evict and MaxLoaded rules to the loads it
// matches.
type Rule struct {
	When      string       `yaml:"when,omitempty" json:"when,omitempty"`
	Evict     *EvictAction `yaml:"evict,omitempty" json:"evict,omitempty"`
	Idle      *IdleAction  `yaml:"idle,omitempty" json:"idle,omitempty"`
	MaxLoaded int          `yaml:"max_loaded,omitempty" json:"max_loaded,omitempty"`
}

// Duration is a time.Duration written as "30m".
type Duration struct{ time.Duration }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil || v <= 0 {
		return fmt.Errorf("line %d: invalid duration %q", n.Line, s)
	}
	d.Duration = v
	return nil
}

// MarshalYAML writes the duration as a string.
func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// MarshalJSON writes the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(d.String())), nil }

// Policy is the node's scheduling policy.
//
// Targets are what loads: a model ("Qwen-27B") or an install ("comfyui").
// A pattern matches an instance when it equals (or path.Match-globs) its
// model id, its install id, or "install/model".
type Policy struct {
	Groups   map[string]Group     `yaml:"groups,omitempty" json:"groups"`
	Priority map[string]int       `yaml:"priority,omitempty" json:"priority"` // pattern → priority (higher stays longer); default 0
	Claims   map[string]Resources `yaml:"claims,omitempty" json:"claims"`     // pattern → resources it needs (overrides estimates)
	Prefer   map[string]string    `yaml:"prefer,omitempty" json:"prefer"`     // pattern → free | stop (overrides the recipe)
	Reserve  Resources            `yaml:"reserve,omitempty" json:"reserve"`   // headroom kept free per resource
	Rules    []Rule               `yaml:"rules,omitempty" json:"rules"`
}

// ParsePolicy strictly parses and validates a policy document. Empty input
// is the empty policy.
func ParsePolicy(data []byte) (*Policy, error) {
	p := &Policy{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(p); err != nil && !errors.Is(err, io.EOF) {
		detail := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(err.Error(), "yaml: "), "unmarshal errors:"))
		return nil, fmt.Errorf("this isn't a valid policy (check the indentation and field names): %s", detail)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

// Marshal renders the policy as YAML.
func (p *Policy) Marshal() ([]byte, error) { return yaml.Marshal(p) }

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func checkPattern(field, pat string) error {
	if pat == "" {
		return fmt.Errorf("%s: empty pattern", field)
	}
	if _, err := path.Match(pat, ""); err != nil {
		return fmt.Errorf("%s: bad pattern %q", field, pat)
	}
	return nil
}

func checkVia(field, v string) error {
	if v != "" && v != ViaFree && v != ViaStop {
		return fmt.Errorf("%s: via must be free or stop", field)
	}
	return nil
}

func (p *Policy) checkSelector(field string, s Selector) error {
	if s.Group != "" {
		if _, ok := p.Groups[s.Group]; !ok {
			return fmt.Errorf("%s: unknown group %q", field, s.Group)
		}
	}
	if s.Target != "" {
		if err := checkPattern(field+".target", s.Target); err != nil {
			return err
		}
	}
	if s.Kind != "" && s.Kind != "runner" && s.Kind != "service" {
		return fmt.Errorf("%s: kind must be runner or service", field)
	}
	return nil
}

// Validate checks the policy, including that rule expressions compile.
func (p *Policy) Validate() error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	for name, g := range p.Groups {
		if !nameRe.MatchString(name) {
			add(fmt.Errorf("groups: invalid name %q", name))
		}
		switch g.Mode {
		case ModeSwap, ModeExclusive, ModePersistent, ModeShared:
		default:
			add(fmt.Errorf("groups.%s: mode must be swap, exclusive, persistent or shared", name))
		}
		if len(g.Members) == 0 {
			add(fmt.Errorf("groups.%s: no members", name))
		}
		for _, m := range g.Members {
			add(checkPattern("groups."+name+".members", m))
		}
	}
	for pat := range p.Priority {
		add(checkPattern("priority", pat))
	}
	for pat, rs := range p.Claims {
		add(checkPattern("claims", pat))
		for r, b := range rs {
			if b < 0 || !resourceRe.MatchString(r) {
				add(fmt.Errorf("claims.%s: bad resource %q", pat, r))
			}
		}
	}
	for pat, v := range p.Prefer {
		add(checkPattern("prefer", pat))
		if v != ViaFree && v != ViaStop {
			add(fmt.Errorf("prefer.%s: must be free or stop", pat))
		}
	}
	for r, b := range p.Reserve {
		if b < 0 || !resourceRe.MatchString(r) {
			add(fmt.Errorf("reserve: bad resource %q", r))
		}
	}
	for i, r := range p.Rules {
		f := fmt.Sprintf("rules[%d]", i)
		n := 0
		if r.Evict != nil {
			n++
			add(p.checkSelector(f+".evict", r.Evict.Selector))
			add(checkVia(f+".evict", r.Evict.Via))
			if r.Evict.Selector.empty() {
				add(fmt.Errorf("%s.evict: say what to evict (group, target or kind)", f))
			}
		}
		if r.Idle != nil {
			n++
			add(p.checkSelector(f+".idle", r.Idle.Selector))
			add(checkVia(f+".idle", r.Idle.Via))
			if r.Idle.After.Duration < time.Minute {
				add(fmt.Errorf("%s.idle.after must be at least 1m", f))
			}
			if r.When != "" {
				add(fmt.Errorf("%s: idle rules don't take when (use target/group/kind)", f))
			}
		}
		if r.MaxLoaded != 0 {
			n++
			if r.MaxLoaded < 1 {
				add(fmt.Errorf("%s.max_loaded must be at least 1", f))
			}
		}
		if n != 1 {
			add(fmt.Errorf("%s: needs exactly one of evict, idle, max_loaded", f))
		}
		if r.When != "" {
			add(validateWhen(f+".when", r.When))
		}
	}
	return errors.Join(errs...)
}

var resourceRe = regexp.MustCompile(`^(ram|gpu[0-9]{1,2})$`)

// whenSample is a representative environment for compile-checking rules.
var whenSample = expr.Env{
	"loading": map[string]any{"id": "", "model": "", "install": "", "kind": "", "groups": []any{}},
	"loaded":  []any{},
}

func validateWhen(field, src string) error {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
	}
	if _, err := expr.EvalBool(s, whenSample); err != nil {
		return fmt.Errorf("%s: %v", field, err)
	}
	return nil
}

// evalWhen evaluates a rule condition ("" is true).
func evalWhen(src string, env expr.Env) (bool, error) {
	s := strings.TrimSpace(src)
	if s == "" {
		return true, nil
	}
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
	}
	return expr.EvalBool(s, env)
}

// match reports whether pattern matches any of the instance's names.
func match(pattern string, names ...string) bool {
	for _, n := range names {
		if n == "" {
			continue
		}
		if pattern == n {
			return true
		}
		if ok, _ := path.Match(pattern, n); ok {
			return true
		}
	}
	return false
}

// GroupsOf returns the sorted names of the groups a target belongs to.
func (p *Policy) GroupsOf(names ...string) []string {
	var out []string
	for name, g := range p.Groups {
		for _, m := range g.Members {
			if match(m, names...) {
				out = append(out, name)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// PriorityOf returns the highest priority any matching pattern assigns.
func (p *Policy) PriorityOf(names ...string) int {
	best, found := 0, false
	for pat, v := range p.Priority {
		if match(pat, names...) && (!found || v > best) {
			best, found = v, true
		}
	}
	return best
}

// ClaimsOf returns declared claims for a target (most specific pattern wins:
// an exact name beats a glob), or nil.
func (p *Policy) ClaimsOf(names ...string) Resources {
	for _, n := range names {
		if r, ok := p.Claims[n]; ok {
			return r
		}
	}
	pats := make([]string, 0, len(p.Claims))
	for pat := range p.Claims {
		pats = append(pats, pat)
	}
	sort.Strings(pats)
	for _, pat := range pats {
		if match(pat, names...) {
			return p.Claims[pat]
		}
	}
	return nil
}

// PreferOf returns the policy's eviction preference for a target, or "".
func (p *Policy) PreferOf(names ...string) string {
	for _, n := range names {
		if v, ok := p.Prefer[n]; ok {
			return v
		}
	}
	pats := make([]string, 0, len(p.Prefer))
	for pat := range p.Prefer {
		pats = append(pats, pat)
	}
	sort.Strings(pats)
	for _, pat := range pats {
		if match(pat, names...) {
			return p.Prefer[pat]
		}
	}
	return ""
}

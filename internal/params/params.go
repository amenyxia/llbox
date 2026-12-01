// Package params describes an engine's settings (its "params catalog") so the
// UI can render a friendly editor, and discovers extra flags from an engine's
// --help output so nothing the engine supports is out of reach.
//
// A catalog is curated YAML shipped with a recipe. Curated entries carry
// plain-language labels, ranges and choices; ParseHelp/Merge add every other
// flag the installed engine build reports, marked Discovered, so the catalog
// can lag behind the engine without hiding new options.
package params

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Param types.
const (
	TypeInt    = "int"
	TypeFloat  = "float"
	TypeBool   = "bool"
	TypeString = "string"
	TypePath   = "path"
	TypeChoice = "choice"
)

// GroupAdvanced is the group given to discovered (non-curated) params.
const GroupAdvanced = "Advanced"

// Option is one allowed value of a choice param.
type Option struct {
	Value string `yaml:"value" json:"value"`
	Label string `yaml:"label" json:"label,omitempty"`
}

// Param describes one engine setting.
type Param struct {
	// Key is the canonical name used in model params: the long flag without
	// dashes (e.g. "ctx-size").
	Key string `yaml:"key" json:"key"`
	// Aliases are the other spellings (short flags, alternate long flags)
	// without dashes; INI files and users use these.
	Aliases []string `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Label   string   `yaml:"label" json:"label"`
	Help    string   `yaml:"help,omitempty" json:"help,omitempty"`
	// Type is int, float, bool, string, path or choice.
	Type    string   `yaml:"type" json:"type"`
	Default any      `yaml:"default,omitempty" json:"default,omitempty"`
	Min     *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max     *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	Step    *float64 `yaml:"step,omitempty" json:"step,omitempty"`
	// Unit is a display unit such as "tokens" or "MiB".
	Unit    string   `yaml:"unit,omitempty" json:"unit,omitempty"`
	Options []Option `yaml:"options,omitempty" json:"options,omitempty"`
	// Basic marks params shown in the simple editor.
	Basic bool   `yaml:"basic,omitempty" json:"basic,omitempty"`
	Group string `yaml:"group,omitempty" json:"group,omitempty"`
	// Discovered is true for params that came from --help, not the curated file.
	Discovered bool `yaml:"-" json:"discovered,omitempty"`
}

// Catalog is an engine's parameter list.
type Catalog struct {
	Engine string  `yaml:"engine" json:"engine"`
	Params []Param `yaml:"params" json:"params"`
}

// ParseCatalog parses and strictly validates a catalog YAML document: unknown
// fields, bad types, empty keys, and duplicate keys/aliases are errors, so a
// typo in the shipped file fails loudly in tests rather than silently in the UI.
func ParseCatalog(data []byte) (*Catalog, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var c Catalog
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("params: empty catalog")
		}
		return nil, fmt.Errorf("params: parse catalog: %w", err)
	}
	seen := map[string]string{} // name -> owning key
	for i := range c.Params {
		p := &c.Params[i]
		if err := p.check(); err != nil {
			return nil, fmt.Errorf("params: param #%d: %w", i+1, err)
		}
		for _, n := range append([]string{p.Key}, p.Aliases...) {
			if owner, dup := seen[n]; dup {
				return nil, fmt.Errorf("params: name %q of %q already used by %q", n, p.Key, owner)
			}
			seen[n] = p.Key
		}
	}
	return &c, nil
}

// check validates the static shape of a curated param.
func (p *Param) check() error {
	names := append([]string{p.Key}, p.Aliases...)
	for _, n := range names {
		if n == "" {
			return fmt.Errorf("key %q: empty key or alias", p.Key)
		}
		if strings.HasPrefix(n, "-") || strings.ContainsAny(n, " \t=") {
			return fmt.Errorf("key %q: invalid name %q (use the flag without dashes)", p.Key, n)
		}
	}
	switch p.Type {
	case TypeInt, TypeFloat, TypeBool, TypeString, TypePath, TypeChoice:
	default:
		return fmt.Errorf("key %q: unknown type %q", p.Key, p.Type)
	}
	if p.Type == TypeChoice && len(p.Options) == 0 {
		return fmt.Errorf("key %q: choice param needs options", p.Key)
	}
	if p.Type != TypeChoice && len(p.Options) > 0 {
		return fmt.Errorf("key %q: options only apply to type choice", p.Key)
	}
	if p.Label == "" {
		return fmt.Errorf("key %q: missing label", p.Key)
	}
	if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
		return fmt.Errorf("key %q: min %v > max %v", p.Key, *p.Min, *p.Max)
	}
	if p.Default != nil {
		if _, err := p.Validate(p.Default); err != nil {
			return fmt.Errorf("key %q: bad default: %w", p.Key, err)
		}
	}
	return nil
}

// Lookup finds a param by canonical key or any alias.
func (c *Catalog) Lookup(keyOrAlias string) (*Param, bool) {
	for i := range c.Params {
		p := &c.Params[i]
		if p.Key == keyOrAlias {
			return p, true
		}
		for _, a := range p.Aliases {
			if a == keyOrAlias {
				return p, true
			}
		}
	}
	return nil, false
}

// Canonical maps an alias to its canonical key. Unknown names come back
// unchanged so passthrough flags survive.
func (c *Catalog) Canonical(key string) string {
	if p, ok := c.Lookup(key); ok {
		return p.Key
	}
	return key
}

// Merge returns the curated params followed by discovered ones that the
// curated catalog does not already cover (matched on any shared key/alias).
// Discovered params land in the Advanced group. The inputs are not modified.
func Merge(curated *Catalog, discovered []Param) *Catalog {
	out := &Catalog{}
	taken := map[string]bool{}
	if curated != nil {
		out.Engine = curated.Engine
		out.Params = append(out.Params, curated.Params...)
		for _, p := range curated.Params {
			taken[p.Key] = true
			for _, a := range p.Aliases {
				taken[a] = true
			}
		}
	}
	for _, d := range discovered {
		covered := taken[d.Key]
		for _, a := range d.Aliases {
			covered = covered || taken[a]
		}
		if covered {
			continue
		}
		d.Group = GroupAdvanced
		d.Discovered = true
		out.Params = append(out.Params, d)
		taken[d.Key] = true
		for _, a := range d.Aliases {
			taken[a] = true
		}
	}
	return out
}

// Validate coerces v (typed or a string, as stored in INI files and forms)
// to the param's type and checks range/choices. The result is int, float64,
// bool or string according to Type.
func (p *Param) Validate(v any) (any, error) {
	switch p.Type {
	case TypeInt:
		n, err := toFloat(v, true)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Key, err)
		}
		if err := p.inRange(n); err != nil {
			return nil, err
		}
		return int(n), nil
	case TypeFloat:
		n, err := toFloat(v, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Key, err)
		}
		if err := p.inRange(n); err != nil {
			return nil, err
		}
		return n, nil
	case TypeBool:
		return toBool(v, p.Key)
	case TypeString, TypePath:
		s, err := toString(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Key, err)
		}
		if strings.ContainsRune(s, 0) {
			return nil, fmt.Errorf("%s: value contains a NUL byte", p.Key)
		}
		return s, nil
	case TypeChoice:
		s, err := toString(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Key, err)
		}
		s = strings.TrimSpace(s)
		for _, o := range p.Options {
			if o.Value == s {
				return s, nil
			}
		}
		vals := make([]string, len(p.Options))
		for i, o := range p.Options {
			vals[i] = o.Value
		}
		return nil, fmt.Errorf("%s: %q is not one of %s", p.Key, s, strings.Join(vals, ", "))
	}
	return nil, fmt.Errorf("%s: unknown type %q", p.Key, p.Type)
}

func (p *Param) inRange(n float64) error {
	if p.Min != nil && n < *p.Min {
		return fmt.Errorf("%s: %v is below the minimum %v", p.Key, n, *p.Min)
	}
	if p.Max != nil && n > *p.Max {
		return fmt.Errorf("%s: %v is above the maximum %v", p.Key, n, *p.Max)
	}
	return nil
}

func toFloat(v any, integer bool) (float64, error) {
	var f float64
	switch x := v.(type) {
	case int:
		f = float64(x)
	case int8:
		f = float64(x)
	case int16:
		f = float64(x)
	case int32:
		f = float64(x)
	case int64:
		f = float64(x)
	case uint:
		f = float64(x)
	case uint8:
		f = float64(x)
	case uint16:
		f = float64(x)
	case uint32:
		f = float64(x)
	case uint64:
		f = float64(x)
	case float32:
		f = float64(x)
	case float64:
		f = x
	case string:
		s := strings.TrimSpace(x)
		if integer {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("%q is not a whole number", x)
			}
			return float64(n), nil
		}
		g, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a number", x)
		}
		f = g
	default:
		return 0, fmt.Errorf("cannot use %T as a number", v)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("not a finite number")
	}
	if integer && f != math.Trunc(f) {
		return 0, fmt.Errorf("%v is not a whole number", f)
	}
	return f, nil
}

func toBool(v any, key string) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "1", "on", "yes", "y", "enabled":
			return true, nil
		case "false", "0", "off", "no", "n", "disabled":
			return false, nil
		}
		return false, fmt.Errorf("%s: %q is not true or false", key, x)
	}
	if n, err := toFloat(v, true); err == nil && (n == 0 || n == 1) {
		return n == 1, nil
	}
	return false, fmt.Errorf("%s: cannot use %T as true/false", key, v)
}

func toString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case bool, int, int64, float64, float32, int32, uint, uint64:
		return fmt.Sprint(x), nil
	}
	return "", fmt.Errorf("cannot use %T as text", v)
}

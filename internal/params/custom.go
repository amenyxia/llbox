package params

import "strings"

// CustomParam overrides an existing parameter or adds a new custom parameter
// on a specific engine install.
type CustomParam struct {
	Key     string   `json:"key"`
	Label   string   `json:"label,omitempty"`
	Help    string   `json:"help,omitempty"`
	Type    string   `json:"type,omitempty"` // int|float|bool|string|path|choice
	Group   string   `json:"group,omitempty"`
	Default string   `json:"default,omitempty"`
	Unit    string   `json:"unit,omitempty"`
	Options []string `json:"options,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Step    *float64 `json:"step,omitempty"`
	Basic   *bool    `json:"basic,omitempty"`  // promote to Basic or demote to Advanced
	Hidden  bool     `json:"hidden,omitempty"` // hide from structured editor
}

// ApplyCustom returns a deep copy of cat (or an empty Catalog if cat is nil)
// with overrides applied. Matching is canonical/case-insensitive against keys
// and aliases. Matching overrides with Hidden=true remove the parameter;
// non-matching overrides with Hidden=false are appended as new parameters.
func ApplyCustom(cat *Catalog, overrides []CustomParam) *Catalog {
	out := cloneCatalog(cat)
	for _, o := range overrides {
		key := strings.TrimSpace(o.Key)
		if key == "" {
			continue
		}
		idx := findParam(out.Params, key)
		if idx >= 0 {
			if o.Hidden {
				out.Params = append(out.Params[:idx], out.Params[idx+1:]...)
				continue
			}
			applyOverride(&out.Params[idx], o)
			continue
		}
		if o.Hidden {
			continue
		}
		out.Params = append(out.Params, newCustomParam(key, o))
	}
	return out
}

func cloneCatalog(cat *Catalog) *Catalog {
	if cat == nil {
		return &Catalog{Params: []Param{}}
	}
	out := &Catalog{
		Engine: cat.Engine,
		Params: make([]Param, len(cat.Params)),
	}
	for i, p := range cat.Params {
		out.Params[i] = cloneParam(p)
	}
	return out
}

func cloneParam(p Param) Param {
	if p.Aliases != nil {
		p.Aliases = append([]string(nil), p.Aliases...)
	}
	if p.Options != nil {
		p.Options = append([]Option(nil), p.Options...)
	}
	p.Min = cloneFloatPtr(p.Min)
	p.Max = cloneFloatPtr(p.Max)
	p.Step = cloneFloatPtr(p.Step)
	return p
}

func cloneFloatPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func findParam(list []Param, key string) int {
	for i := range list {
		if list[i].Key == key {
			return i
		}
	}
	for i := range list {
		if strings.EqualFold(list[i].Key, key) {
			return i
		}
	}
	for i := range list {
		for _, a := range list[i].Aliases {
			if a == key {
				return i
			}
		}
	}
	for i := range list {
		for _, a := range list[i].Aliases {
			if strings.EqualFold(a, key) {
				return i
			}
		}
	}
	return -1
}

func toOptions(opts []string) []Option {
	if len(opts) == 0 {
		return nil
	}
	out := make([]Option, len(opts))
	for i, v := range opts {
		out[i] = Option{Value: v, Label: v}
	}
	return out
}

func applyOverride(p *Param, o CustomParam) {
	if o.Label != "" {
		p.Label = o.Label
	}
	if o.Help != "" {
		p.Help = o.Help
	}
	if o.Type != "" {
		p.Type = o.Type
	}
	if o.Group != "" {
		p.Group = o.Group
	}
	if o.Default != "" {
		p.Default = o.Default
	}
	if o.Unit != "" {
		p.Unit = o.Unit
	}
	if len(o.Options) > 0 {
		p.Options = toOptions(o.Options)
	}
	if o.Min != nil {
		p.Min = cloneFloatPtr(o.Min)
	}
	if o.Max != nil {
		p.Max = cloneFloatPtr(o.Max)
	}
	if o.Step != nil {
		p.Step = cloneFloatPtr(o.Step)
	}
	if o.Basic != nil {
		p.Basic = *o.Basic
	}
}

func newCustomParam(key string, o CustomParam) Param {
	typ := o.Type
	if typ == "" {
		typ = TypeString
	}
	group := o.Group
	if group == "" {
		group = "Custom"
	}
	label := o.Label
	if label == "" {
		label = key
	}
	basic := true
	if o.Basic != nil {
		basic = *o.Basic
	}
	var def any
	if o.Default != "" {
		def = o.Default
	}
	return Param{
		Key:     key,
		Label:   label,
		Help:    o.Help,
		Type:    typ,
		Group:   group,
		Default: def,
		Unit:    o.Unit,
		Options: toOptions(o.Options),
		Min:     cloneFloatPtr(o.Min),
		Max:     cloneFloatPtr(o.Max),
		Step:    cloneFloatPtr(o.Step),
		Basic:   basic,
	}
}

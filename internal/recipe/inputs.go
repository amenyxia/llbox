package recipe

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"

	"github.com/amenyxia/llbox/internal/expr"
)

// OptionView is an option as shown in the UI.
type OptionView struct {
	Value     any    `json:"value"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
}

// InputView is one input as the UI renders it.
type InputView struct {
	Name     string       `json:"name"`
	Type     string       `json:"type"`
	Label    string       `json:"label"`
	Help     string       `json:"help,omitempty"`
	Value    any          `json:"value"`
	Default  any          `json:"default"`
	Options  []OptionView `json:"options,omitempty"`
	Min      *float64     `json:"min,omitempty"`
	Max      *float64     `json:"max,omitempty"`
	Step     *float64     `json:"step,omitempty"`
	Advanced bool         `json:"advanced"`
	Visible  bool         `json:"visible"`
}

func fieldErr(in *Input, format string, a ...any) error {
	return &ParseError{Line: in.Line, Field: "inputs." + in.Name, Message: fmt.Sprintf(format, a...)}
}

// copyEnv shallow-copies facts so inputs can be layered on top.
func copyEnv(facts expr.Env) expr.Env {
	env := make(expr.Env, len(facts)+4)
	for k, v := range facts {
		env[k] = v
	}
	return env
}

// evalWhen evaluates a `when`/`check` condition. Empty means true; a string
// without templates is read as a boolean literal (true unless "false"/"0").
func evalWhen(s string, env expr.Env) (bool, error) {
	if s == "" {
		return true, nil
	}
	if !expr.HasTemplate(s) {
		if b, err := strconv.ParseBool(s); err == nil {
			return b, nil
		}
		return true, nil
	}
	v, err := expr.Value(s, env)
	if err != nil {
		return false, err
	}
	return expr.Truthy(v), nil
}

// ResolveInputs evaluates inputs in declaration order. Each default and
// `when` sees the facts plus earlier inputs as `inputs.<name>`; choice
// defaults additionally see `available` (the values of options whose `when`
// holds), so `${{ first(available) }}` picks the first usable option.
//
// Values in given override defaults for visible inputs; given values for
// hidden inputs are ignored (hidden inputs keep their default, which keeps a
// stale value from an earlier form state from failing validation). Given
// values are validated: type, number range, and choices must be available
// options. Unknown given keys are errors. All problems are returned joined,
// each a *ParseError with Field "inputs.<name>"; values and views are still
// returned for the inputs that resolved.
func (r *Recipe) ResolveInputs(facts expr.Env, given map[string]any) (map[string]any, []InputView, error) {
	env := copyEnv(facts)
	values := make(map[string]any, len(r.Inputs))
	env["inputs"] = values
	var errs []error
	views := make([]InputView, 0, len(r.Inputs))

	declared := map[string]bool{}
	for _, in := range r.Inputs {
		declared[in.Name] = true
	}
	var unknown []string
	for k := range given {
		if !declared[k] {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		errs = append(errs, &ParseError{Field: "inputs." + k, Message: "unknown input"})
	}

	for i := range r.Inputs {
		in := &r.Inputs[i]
		view := InputView{Name: in.Name, Type: in.Type, Label: in.Label, Help: in.Help,
			Min: in.Min, Max: in.Max, Step: in.Step, Advanced: in.Advanced, Visible: true}
		if in.Label == "" {
			view.Label = in.Name
		}
		delete(env, "available")

		visible, err := evalWhen(in.When, env)
		if err != nil {
			errs = append(errs, fieldErr(in, "when: %v", err))
			visible = true
		}
		view.Visible = visible

		var avail []any
		if in.Type == "choice" {
			for _, o := range in.Options {
				ok, err := evalWhen(o.When, env)
				if err != nil {
					errs = append(errs, fieldErr(in, "option %v: %v", o.Value, err))
				}
				view.Options = append(view.Options, OptionView{Value: o.Value, Label: o.Label, Available: ok})
				if ok {
					avail = append(avail, o.Value)
				}
			}
			env["available"] = avail
		}

		def, err := r.defaultFor(in, env, avail)
		if err != nil {
			errs = append(errs, err)
		}
		view.Default = def
		val := def
		if g, ok := given[in.Name]; ok && visible {
			val, err = coerceInput(in, g, avail, facts)
			if err != nil {
				errs = append(errs, err)
				val = def
			}
		}
		values[in.Name] = val
		view.Value = val
		views = append(views, view)
	}
	delete(env, "available")
	return values, views, errors.Join(errs...)
}

// defaultFor computes and normalises an input's default.
func (r *Recipe) defaultFor(in *Input, env expr.Env, avail []any) (any, error) {
	var raw any
	switch d := in.Default.(type) {
	case nil:
		raw = nil
	case string:
		v, err := expr.Value(d, env)
		if err != nil {
			return nil, fieldErr(in, "default: %v", err)
		}
		raw = v
	default:
		raw = d
	}
	if raw == nil {
		switch in.Type {
		case "choice":
			if len(avail) == 0 {
				return nil, fieldErr(in, "no available option")
			}
			return avail[0], nil
		case "bool":
			return false, nil
		case "number":
			if in.Min != nil {
				return *in.Min, nil
			}
			return float64(0), nil
		case "devices":
			return []any{}, nil
		default:
			return "", nil
		}
	}
	v, err := coerceInput(in, raw, avail, nil)
	if err != nil {
		return nil, fmt.Errorf("default: %w", err)
	}
	return v, nil
}

// coerceInput normalises v to the input's type and validates it.
func coerceInput(in *Input, v any, avail []any, facts expr.Env) (any, error) {
	switch in.Type {
	case "bool":
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			if b, err := strconv.ParseBool(x); err == nil {
				return b, nil
			}
		}
		return nil, fieldErr(in, "expected true or false, got %v", v)
	case "number":
		f, ok := toFloat(v)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fieldErr(in, "expected a number, got %v", v)
		}
		if in.Min != nil && f < *in.Min {
			return nil, fieldErr(in, "%v is below the minimum %v", f, *in.Min)
		}
		if in.Max != nil && f > *in.Max {
			return nil, fieldErr(in, "%v is above the maximum %v", f, *in.Max)
		}
		return f, nil
	case "text", "path", "secret":
		if v == nil {
			return "", nil
		}
		s, err := expr.Format(v)
		if err != nil {
			return nil, fieldErr(in, "expected text, got %T", v)
		}
		return s, nil
	case "choice":
		for _, a := range avail {
			if fmt.Sprint(a) == fmt.Sprint(v) {
				return a, nil
			}
		}
		for _, o := range in.Options {
			if fmt.Sprint(o.Value) == fmt.Sprint(v) {
				return nil, fieldErr(in, "option %v is not available on this machine", v)
			}
		}
		return nil, fieldErr(in, "%v is not one of the options", v)
	case "devices":
		items, ok := toList(v)
		if !ok {
			return nil, fieldErr(in, "expected a list of devices, got %T", v)
		}
		out := make([]any, 0, len(items))
		for _, it := range items {
			if rv := reflect.ValueOf(it); rv.IsValid() && rv.Kind() == reflect.Map {
				out = append(out, it)
				continue
			}
			// A bare index (or numeric string) selects a detected GPU.
			idx, ok := toFloat(it)
			if !ok {
				return nil, fieldErr(in, "device must be a GPU object or index, got %v", it)
			}
			g, found := findGPU(facts, int(idx))
			if !found {
				return nil, fieldErr(in, "no GPU with index %v", idx)
			}
			out = append(out, g)
		}
		return out, nil
	}
	return v, nil
}

func findGPU(facts expr.Env, idx int) (any, bool) {
	items, _ := toList(facts["gpus"])
	for _, g := range items {
		rv := reflect.ValueOf(g)
		if rv.IsValid() && rv.Kind() == reflect.Map {
			for _, k := range rv.MapKeys() {
				if k.Kind() == reflect.String && k.String() == "index" {
					if f, ok := toFloat(rv.MapIndex(k).Interface()); ok && int(f) == idx {
						return g, true
					}
				}
			}
		}
	}
	return nil, false
}

func toList(v any) ([]any, bool) {
	if l, ok := v.([]any); ok {
		return l, true
	}
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return nil, true // nil is the empty list
	}
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := range out {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	case nil, bool:
		return 0, false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(rv.Uint()), true
	case reflect.Float32, reflect.Float64:
		return rv.Float(), true
	}
	return 0, false
}

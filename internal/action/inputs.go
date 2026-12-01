package action

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/amenyxia/llbox/internal/expr"
)

const maxTextInput = 1 << 20

// normNum converts any integer or float kind to float64 so values compare
// and marshal the same as JSON numbers.
func normNum(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int8:
		return float64(x)
	case int16:
		return float64(x)
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case uint:
		return float64(x)
	case uint8:
		return float64(x)
	case uint16:
		return float64(x)
	case uint32:
		return float64(x)
	case uint64:
		return float64(x)
	case float32:
		return float64(x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
	}
	return v
}

// CoerceInputs validates user inputs against the declaration: types
// (numbers from JSON numbers or numeric strings, bools, choice membership,
// min/max), required, defaults filled; unknown inputs rejected.
// Errors are *InputError{Field, Message}.
func CoerceInputs(a *Action, given map[string]any) (map[string]any, error) {
	if a == nil {
		return nil, &InputError{Message: "no action"}
	}
	decl := make(map[string]*Input, len(a.Inputs))
	for i := range a.Inputs {
		decl[a.Inputs[i].Name] = &a.Inputs[i]
	}
	for k := range given {
		if decl[k] == nil {
			return nil, &InputError{Field: k, Message: "unknown input"}
		}
	}
	out := make(map[string]any, len(a.Inputs))
	for i := range a.Inputs {
		in := &a.Inputs[i]
		v, present := given[in.Name]
		if present && v != nil {
			if s, ok := v.(string); ok && s == "" && in.Type != "text" && in.Type != "secret" {
				present = false // an empty form field means "not given"
			}
		} else {
			present = false
		}
		if !present {
			if in.Default != nil {
				v, present = in.Default, true
			} else if in.Required {
				return nil, &InputError{Field: in.Name, Message: "is required"}
			}
		}
		if !present {
			switch in.Type {
			case "text", "secret":
				out[in.Name] = ""
			case "bool":
				out[in.Name] = false
			default:
				out[in.Name] = nil
			}
			continue
		}
		c, err := coerceOne(in, v)
		if err != nil {
			return nil, &InputError{Field: in.Name, Message: err.Error()}
		}
		if in.Required && (in.Type == "text" || in.Type == "secret") && c == "" {
			return nil, &InputError{Field: in.Name, Message: "is required"}
		}
		out[in.Name] = c
	}
	return out, nil
}

func coerceOne(in *Input, v any) (any, error) {
	v = normNum(v)
	switch in.Type {
	case "number":
		var f float64
		switch x := v.(type) {
		case float64:
			f = x
		case string:
			var err error
			f, err = strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				return nil, fmt.Errorf("expected a number")
			}
		default:
			return nil, fmt.Errorf("expected a number")
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("expected a finite number")
		}
		if in.Min != nil && f < *in.Min {
			return nil, fmt.Errorf("must be at least %s", fmtNum(*in.Min))
		}
		if in.Max != nil && f > *in.Max {
			return nil, fmt.Errorf("must be at most %s", fmtNum(*in.Max))
		}
		return f, nil
	case "bool":
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			switch strings.ToLower(strings.TrimSpace(x)) {
			case "true", "1", "yes", "on":
				return true, nil
			case "false", "0", "no", "off":
				return false, nil
			}
		}
		return nil, fmt.Errorf("expected true or false")
	case "text", "secret":
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case float64, bool:
			s, _ = expr.Format(x)
		default:
			return nil, fmt.Errorf("expected text")
		}
		if len(s) > maxTextInput {
			return nil, fmt.Errorf("too long (max %d bytes)", maxTextInput)
		}
		if strings.IndexByte(s, 0) >= 0 {
			return nil, fmt.Errorf("must not contain NUL bytes")
		}
		return s, nil
	case "choice":
		switch v.(type) {
		case string, float64, bool:
		default:
			return nil, fmt.Errorf("expected one of the listed options")
		}
		want, _ := expr.Format(v)
		for _, o := range in.Options {
			if got, _ := expr.Format(normNum(o.Value)); got == want {
				return normNum(o.Value), nil
			}
		}
		return nil, fmt.Errorf("not one of the listed options")
	}
	return nil, fmt.Errorf("unsupported input type %q", in.Type)
}

func fmtNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

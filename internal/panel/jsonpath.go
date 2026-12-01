package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxPathLen     = 1024
	maxPathSteps   = 64
	maxPathResults = 10000
	maxExtractJSON = 8 << 20
)

type stepKind int

const (
	stepKey   stepKind = iota // .key (also .length on arrays, strings, maps without that key)
	stepQuote                 // ["key"]
	stepIndex                 // [n]
	stepAll                   // [*]
)

type pathStep struct {
	kind stepKind
	key  string
	idx  int
}

func parsePath(p string) ([]pathStep, error) {
	if len(p) > maxPathLen {
		return nil, fmt.Errorf("path too long (max %d bytes)", maxPathLen)
	}
	if !strings.HasPrefix(p, "$") {
		return nil, errors.New(`path must start with "$"`)
	}
	var steps []pathStep
	i := 1
	for i < len(p) {
		if len(steps) >= maxPathSteps {
			return nil, fmt.Errorf("path has too many steps (max %d)", maxPathSteps)
		}
		switch p[i] {
		case '.':
			j := i + 1
			for j < len(p) && p[j] != '.' && p[j] != '[' {
				j++
			}
			if j == i+1 {
				return nil, fmt.Errorf("empty key at offset %d", i)
			}
			steps = append(steps, pathStep{kind: stepKey, key: p[i+1 : j]})
			i = j
		case '[':
			i++
			if i >= len(p) {
				return nil, errors.New("unterminated [")
			}
			switch c := p[i]; {
			case c == '*':
				i++
				if i >= len(p) || p[i] != ']' {
					return nil, errors.New("expected ] after *")
				}
				i++
				steps = append(steps, pathStep{kind: stepAll})
			case c == '"' || c == '\'':
				var sb strings.Builder
				i++
				closed := false
				for i < len(p) {
					ch := p[i]
					if ch == '\\' {
						if i+1 >= len(p) || (p[i+1] != '\\' && p[i+1] != '"' && p[i+1] != '\'') {
							return nil, errors.New("bad escape in quoted key")
						}
						sb.WriteByte(p[i+1])
						i += 2
						continue
					}
					if ch == c {
						closed = true
						i++
						break
					}
					sb.WriteByte(ch)
					i++
				}
				if !closed {
					return nil, errors.New("unterminated quoted key")
				}
				if i >= len(p) || p[i] != ']' {
					return nil, errors.New("expected ] after quoted key")
				}
				i++
				steps = append(steps, pathStep{kind: stepQuote, key: sb.String()})
			default:
				j := i
				if j < len(p) && p[j] == '-' {
					j++
				}
				d := j
				for j < len(p) && p[j] >= '0' && p[j] <= '9' {
					j++
				}
				if j == d {
					return nil, fmt.Errorf("bad index at offset %d", i)
				}
				if j >= len(p) || p[j] != ']' {
					return nil, errors.New("expected ] after index")
				}
				n, err := strconv.Atoi(p[i:j])
				if err != nil {
					return nil, fmt.Errorf("bad index %q", p[i:j])
				}
				steps = append(steps, pathStep{kind: stepIndex, idx: n})
				i = j + 1
			}
		default:
			return nil, fmt.Errorf("unexpected %q at offset %d", p[i], i)
		}
	}
	return steps, nil
}

// ValidatePath reports whether path is valid JSONPath syntax (see JSONPath).
func ValidatePath(path string) error {
	_, err := parsePath(path)
	return err
}

// JSONPath evaluates a small JSONPath subset against a decoded JSON document
// (map[string]any, []any, string, float64, bool, nil): $, .key, ["key"],
// [index], [-1] (negative counts from the end), [*] and .length (length of
// an array, string in runes, or map; a real "length" key on a map wins).
// Bad syntax is an error; a missing key or index yields (nil, false, nil).
// With [*] the result is a []any of every match. It never panics.
func JSONPath(doc any, path string) (any, bool, error) {
	steps, err := parsePath(path)
	if err != nil {
		return nil, false, err
	}
	cur := []any{doc}
	multi := false
	for _, st := range steps {
		var next []any
		for _, v := range cur {
			switch st.kind {
			case stepKey, stepQuote:
				switch t := v.(type) {
				case map[string]any:
					if x, ok := t[st.key]; ok {
						next = append(next, x)
					} else if st.kind == stepKey && st.key == "length" {
						next = append(next, float64(len(t)))
					}
				case []any:
					if st.kind == stepKey && st.key == "length" {
						next = append(next, float64(len(t)))
					}
				case string:
					if st.kind == stepKey && st.key == "length" {
						next = append(next, float64(utf8.RuneCountInString(t)))
					}
				}
			case stepIndex:
				if a, ok := v.([]any); ok {
					i := st.idx
					if i < 0 {
						i += len(a)
					}
					if i >= 0 && i < len(a) {
						next = append(next, a[i])
					}
				}
			case stepAll:
				switch t := v.(type) {
				case []any:
					next = append(next, t...)
				case map[string]any:
					keys := make([]string, 0, len(t))
					for k := range t {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						next = append(next, t[k])
					}
				}
			}
			if len(next) > maxPathResults {
				return nil, false, fmt.Errorf("too many results (max %d)", maxPathResults)
			}
		}
		if st.kind == stepAll {
			multi = true
		}
		cur = next
		if len(cur) == 0 && !multi {
			return nil, false, nil
		}
	}
	if multi {
		if cur == nil {
			cur = []any{}
		}
		return cur, true, nil
	}
	if len(cur) == 0 {
		return nil, false, nil
	}
	return cur[0], true, nil
}

// Extract applies a value widget's extract spec to raw output. Exactly one of
// path (JSONPath over the parsed JSON) or regex (first match, which must have
// exactly one capture group) may be set; with neither, the trimmed text is
// returned. Numeric regex captures become float64.
func Extract(raw []byte, path, regex string) (any, error) {
	switch {
	case path != "" && regex != "":
		return nil, errors.New("extract: set only one of path and regex")
	case path != "":
		if len(raw) > maxExtractJSON {
			return nil, errors.New("extract: response too large")
		}
		if err := ValidatePath(path); err != nil {
			return nil, fmt.Errorf("extract: %w", err)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("extract: response is not JSON: %w", err)
		}
		v, ok, err := JSONPath(doc, path)
		if err != nil {
			return nil, fmt.Errorf("extract: %w", err)
		}
		if !ok {
			return nil, fmt.Errorf("extract: %s not found", path)
		}
		return v, nil
	case regex != "":
		re, err := compileExtractRegex(regex)
		if err != nil {
			return nil, err
		}
		m := re.FindSubmatch(raw)
		if m == nil {
			return nil, errors.New("extract: regex did not match")
		}
		s := strings.TrimSpace(string(m[1]))
		if f, err := strconv.ParseFloat(s, 64); err == nil && !isNaNInf(f) {
			return f, nil
		}
		return s, nil
	}
	return strings.TrimSpace(string(raw)), nil
}

func isNaNInf(f float64) bool {
	return f != f || f > 1.7976931348623157e308 || f < -1.7976931348623157e308
}

func compileExtractRegex(expr string) (*regexp.Regexp, error) {
	if len(expr) > 1024 {
		return nil, errors.New("extract: regex too long")
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("extract: bad regex: %w", err)
	}
	if re.NumSubexp() != 1 {
		return nil, fmt.Errorf("extract: regex needs exactly one capture group, has %d", re.NumSubexp())
	}
	return re, nil
}

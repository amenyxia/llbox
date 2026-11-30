package expr

import (
	"fmt"
	"path"
	"reflect"
	"strconv"
	"strings"

	xe "github.com/expr-lang/expr"
)

// helperOptions registers the recipe helper functions.
func helperOptions() []xe.Option {
	fn := func(name string, f func(args ...any) (any, error)) xe.Option { return xe.Function(name, f) }
	return []xe.Option{
		fn("truthy", func(a ...any) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("truthy takes 1 argument")
			}
			return Truthy(a[0]), nil
		}),
		fn("first", func(a ...any) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("first takes 1 argument")
			}
			items, ok := asList(a[0])
			if !ok || len(items) == 0 {
				return nil, nil
			}
			return items[0], nil
		}),
		fn("join", func(a ...any) (any, error) {
			if len(a) != 2 {
				return nil, fmt.Errorf("join takes (list, separator)")
			}
			items, _ := asList(a[0])
			sep, err := Format(a[1])
			if err != nil {
				return nil, err
			}
			parts := make([]string, 0, len(items))
			for _, it := range items {
				s, err := Format(it)
				if err != nil {
					return nil, err
				}
				parts = append(parts, s)
			}
			return strings.Join(parts, sep), nil
		}),
		fn("default", func(a ...any) (any, error) {
			if len(a) != 2 {
				return nil, fmt.Errorf("default takes (value, fallback)")
			}
			if a[0] == nil || a[0] == "" {
				return a[1], nil
			}
			return a[0], nil
		}),
		fn("version_gte", func(a ...any) (any, error) {
			if len(a) != 2 {
				return nil, fmt.Errorf("version_gte takes 2 arguments")
			}
			x, _ := Format(a[0])
			y, _ := Format(a[1])
			return compareVersions(x, y) >= 0, nil
		}),
		fn("has", func(a ...any) (any, error) {
			if len(a) != 2 {
				return nil, fmt.Errorf("has takes (map, key)")
			}
			rv := reflect.ValueOf(a[0])
			if !rv.IsValid() || rv.Kind() != reflect.Map {
				return false, nil
			}
			k, _ := Format(a[1])
			for _, mk := range rv.MapKeys() {
				if mk.Kind() == reflect.String && mk.String() == k {
					return true, nil
				}
			}
			return false, nil
		}),
		fn("basename", func(a ...any) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("basename takes 1 argument")
			}
			s, _ := Format(a[0])
			s = strings.ReplaceAll(s, "\\", "/")
			if s == "" {
				return "", nil
			}
			return path.Base(s), nil
		}),
		// match_asset builds a glob for a release asset name from tokens,
		// e.g. [os, arch, backend] -> "*linux*amd64*cuda*". The installer
		// matches it case-insensitively against the release's asset names.
		fn("match_asset", func(a ...any) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("match_asset takes a list")
			}
			items, _ := asList(a[0])
			var b strings.Builder
			b.WriteString("*")
			for _, it := range items {
				s, _ := Format(it)
				if s == "" {
					continue
				}
				b.WriteString(strings.ToLower(s))
				b.WriteString("*")
			}
			return b.String(), nil
		}),
	}
}

func asList(v any) ([]any, bool) {
	if l, ok := v.([]any); ok {
		return l, true
	}
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := range out {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

// compareVersions compares dotted numeric versions ("12.8" vs "12.10").
// A leading "v" is ignored and non-numeric suffixes in a component are
// dropped; missing components count as 0.
func compareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionParts(s string) []int {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var out []int
	for _, p := range strings.Split(s, ".") {
		end := 0
		for end < len(p) && p[end] >= '0' && p[end] <= '9' {
			end++
		}
		n, _ := strconv.Atoi(p[:end])
		out = append(out, n)
	}
	return out
}

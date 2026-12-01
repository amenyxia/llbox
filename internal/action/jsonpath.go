package action

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// pathSeg is one step of a parsed JSON path.
type pathSeg struct {
	key      string
	index    int
	kind     byte // 'k' key, 'i' index, '*' wildcard, 'l' length
	hasIndex bool
}

// parsePath parses the JSON path subset: $, .key, ["key"], [index], [-1],
// [*], .length.
func parsePath(s string) ([]pathSeg, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "$") {
		return nil, fmt.Errorf("must start with $")
	}
	s = s[1:]
	var segs []pathSeg
	for len(s) > 0 {
		if len(segs) >= 64 {
			return nil, fmt.Errorf("too long")
		}
		switch s[0] {
		case '.':
			s = s[1:]
			i := 0
			for i < len(s) && s[i] != '.' && s[i] != '[' {
				i++
			}
			k := s[:i]
			if k == "" || !utf8.ValidString(k) {
				return nil, fmt.Errorf("empty or invalid key")
			}
			s = s[i:]
			if k == "length" {
				segs = append(segs, pathSeg{kind: 'l', key: k})
			} else {
				segs = append(segs, pathSeg{kind: 'k', key: k})
			}
		case '[':
			end := strings.IndexByte(s, ']')
			if end < 0 {
				return nil, fmt.Errorf("unterminated [")
			}
			inner := s[1:end]
			s = s[end+1:]
			switch {
			case inner == "*":
				segs = append(segs, pathSeg{kind: '*'})
			case len(inner) >= 2 && (inner[0] == '"' || inner[0] == '\'') && inner[len(inner)-1] == inner[0]:
				segs = append(segs, pathSeg{kind: 'k', key: inner[1 : len(inner)-1]})
			default:
				n, err := strconv.Atoi(inner)
				if err != nil {
					return nil, fmt.Errorf("bad index %q", inner)
				}
				segs = append(segs, pathSeg{kind: 'i', index: n, hasIndex: true})
			}
		default:
			return nil, fmt.Errorf("unexpected %q", s[0])
		}
	}
	return segs, nil
}

// jsonPath evaluates path on a decoded JSON document. Missing → (nil, false, nil).
func jsonPath(doc any, path string) (any, bool, error) {
	segs, err := parsePath(path)
	if err != nil {
		return nil, false, err
	}
	cur := doc
	for _, sg := range segs {
		switch sg.kind {
		case 'k':
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false, nil
			}
			cur, ok = m[sg.key]
			if !ok {
				return nil, false, nil
			}
		case 'i':
			l, ok := cur.([]any)
			if !ok {
				return nil, false, nil
			}
			i := sg.index
			if i < 0 {
				i += len(l)
			}
			if i < 0 || i >= len(l) {
				return nil, false, nil
			}
			cur = l[i]
		case '*':
			switch x := cur.(type) {
			case []any:
				cur = x
			case map[string]any:
				vs := make([]any, 0, len(x))
				for _, v := range x {
					vs = append(vs, v)
				}
				cur = vs
			default:
				return nil, false, nil
			}
		case 'l':
			switch x := cur.(type) {
			case map[string]any:
				if v, ok := x["length"]; ok {
					cur = v
					continue
				}
				cur = float64(len(x))
			case []any:
				cur = float64(len(x))
			case string:
				cur = float64(utf8.RuneCountInString(x))
			default:
				return nil, false, nil
			}
		}
	}
	return cur, true, nil
}

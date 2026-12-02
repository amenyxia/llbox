// Package problem describes located problems in text people edit (recipe and
// policy YAML, models.ini) so the editor can mark the line, and helps find
// the line of a field in a parsed YAML document.
package problem

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Severities.
const (
	Error   = "error"
	Warning = "warning"
)

// Problem is one thing wrong at a place in a text. Line and Column are
// 1-based; 0 means the place isn't known (the problem is about the whole text).
type Problem struct {
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// Errorf-free constructors keep call sites short.

// Err is an error-level problem.
func Err(line, col int, msg string) Problem {
	return Problem{Line: line, Column: col, Severity: Error, Message: msg}
}

// Warn is a warning-level problem.
func Warn(line, col int, msg string) Problem {
	return Problem{Line: line, Column: col, Severity: Warning, Message: msg}
}

var (
	lineRe   = regexp.MustCompile(`^line (\d+)(?:, column (\d+))?:\s*`)
	unknownF = regexp.MustCompile(`field (\S+) not found in type .*$`)
	cannotRe = regexp.MustCompile("cannot unmarshal !!(\\w+) `([^`]*)` into (\\S+)")
)

// FromYAMLError turns an error from the yaml.v3 decoder into problems: a
// *yaml.TypeError carries one "line N: ..." entry per problem, and a syntax
// error one "yaml: line N: ..." message.
func FromYAMLError(err error) []Problem {
	if err == nil {
		return nil
	}
	var te *yaml.TypeError
	if errors.As(err, &te) {
		out := make([]Problem, 0, len(te.Errors))
		for _, s := range te.Errors {
			out = append(out, fromYAMLMessage(s))
		}
		return out
	}
	return []Problem{fromYAMLMessage(err.Error())}
}

func fromYAMLMessage(s string) Problem {
	s = strings.TrimPrefix(s, "yaml: ")
	s = strings.TrimPrefix(s, "unmarshal errors:")
	s = strings.TrimSpace(s)
	p := Problem{Severity: Error}
	if m := lineRe.FindStringSubmatch(s); m != nil {
		p.Line, _ = strconv.Atoi(m[1])
		p.Column, _ = strconv.Atoi(m[2])
		s = s[len(m[0]):]
	}
	s = unknownF.ReplaceAllString(s, `"$1" isn't a setting that goes here`)
	s = cannotRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := cannotRe.FindStringSubmatch(m)
		return "\"" + sm[2] + "\" isn't the right kind of value here (expected " + plainType(sm[3]) + ")"
	})
	p.Message = s
	return p
}

func plainType(t string) string {
	switch {
	case strings.HasPrefix(t, "int"), strings.HasPrefix(t, "uint"):
		return "a whole number"
	case strings.HasPrefix(t, "float"):
		return "a number"
	case t == "bool":
		return "yes or no"
	case t == "string":
		return "text"
	case strings.HasPrefix(t, "[]"):
		return "a list"
	case strings.HasPrefix(t, "map["):
		return "a group of settings"
	}
	return t
}

// Leaves flattens an error (possibly an errors.Join tree) into its leaves.
func Leaves(err error) []error {
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		var out []error
		for _, e := range j.Unwrap() {
			out = append(out, Leaves(e)...)
		}
		return out
	}
	return []error{err}
}

// Locate finds the node a dotted field path such as "rules[1].evict.target"
// or "groups.chat.members" names, starting at root (a mapping, sequence or a
// document node). It returns the deepest node it can reach and whether the
// whole path resolved; when it didn't, the node is the closest parent. Map
// keys may themselves contain dots (patterns like "gpt-4.*").
func Locate(root *yaml.Node, path string) (*yaml.Node, bool) {
	if root == nil {
		return nil, false
	}
	n := root
	if n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
		n = n.Content[0]
	}
	return locate(n, path)
}

func locate(n *yaml.Node, path string) (*yaml.Node, bool) {
	path = strings.TrimPrefix(path, ".")
	if path == "" {
		return n, true
	}
	switch n.Kind {
	case yaml.SequenceNode:
		if !strings.HasPrefix(path, "[") {
			return n, false
		}
		end := strings.IndexByte(path, ']')
		if end < 0 {
			return n, false
		}
		i, err := strconv.Atoi(path[1:end])
		if err != nil || i < 0 || i >= len(n.Content) {
			return n, false
		}
		return locate(n.Content[i], path[end+1:])
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			rest, ok := strings.CutPrefix(path, k)
			if !ok || (rest != "" && rest[0] != '.' && rest[0] != '[') {
				continue
			}
			if rest == "" {
				return n.Content[i], true // the key's own line
			}
			got, ok := locate(n.Content[i+1], rest)
			switch {
			case ok:
				return got, true
			case got == n.Content[i+1]:
				return n.Content[i], false // nothing below resolved: point at the key
			}
			return got, false
		}
	}
	return n, false
}

// FieldRe matches the dotted path a validation message starts with.
var fieldRe = regexp.MustCompile(`^[A-Za-z_][\w*?.\[\]-]*`)

// LeadingField returns the field path a message like `rules[0].evict: say what
// to evict` starts with ("" when it doesn't start with one).
func LeadingField(msg string) string {
	f := fieldRe.FindString(msg)
	return strings.TrimRight(f, ".")
}

// At returns the line and column of the node a field path names (the closest
// parent when it can't be found; 0, 0 when there is nothing to point at).
func At(root *yaml.Node, path string) (line, col int) {
	n, _ := Locate(root, path)
	if n == nil || n.Kind == yaml.DocumentNode {
		return 0, 0
	}
	return n.Line, n.Column
}

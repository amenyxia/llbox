// Package expr evaluates the `${{ expression }}` templates used in recipes.
//
// It wraps github.com/expr-lang/expr and makes it forgiving in the ways
// recipes need: unknown identifiers and missing map keys evaluate to nil,
// member access on nil yields nil instead of an error, and `&&`, `||`, `!`
// and `?:` use truthiness (a tool path string is "true") instead of
// demanding booleans. Expressions are pure: no I/O is reachable.
//
// List helpers such as any/all/map/filter use expr's call syntax, e.g.
// `any(gpus, .vendor == 'nvidia')` or `gpus | any(.vendor == 'nvidia')`.
// The method-call spelling `gpus.any(...)` is not supported by expr's parser.
package expr

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	xe "github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/vm"
)

// Env is the variable environment for an expression.
type Env = map[string]any

const (
	// MaxExprLen bounds a single expression's source length in bytes.
	MaxExprLen = 4096
	// maxCacheEntries bounds the compiled-program cache so hostile recipes
	// cannot grow memory without limit.
	maxCacheEntries = 4096
	maxNodes        = 2000
)

var (
	progCache sync.Map // string -> *vm.Program
	cacheSize atomic.Int64
)

// Eval evaluates one expression. A single surrounding `${{ }}` is accepted
// and stripped, so both "x == 1" and "${{ x == 1 }}" work.
func Eval(src string, env Env) (any, error) {
	if segs, err := scan(src); err == nil {
		if e, ok := singleTemplate(segs); ok {
			src = e
		}
	}
	return evalExpr(src, env)
}

func evalExpr(src string, env Env) (any, error) {
	prog, err := compile(src)
	if err != nil {
		return nil, err
	}
	if env == nil {
		env = Env{}
	}
	out, err := vm.Run(prog, env)
	if err != nil {
		return nil, fmt.Errorf("evaluating %q: %w", abbreviate(src), err)
	}
	return out, nil
}

// EvalBool evaluates src and reduces the result with Truthy.
func EvalBool(src string, env Env) (bool, error) {
	v, err := Eval(src, env)
	if err != nil {
		return false, err
	}
	return Truthy(v), nil
}

// Truthy reports whether v counts as true: nil, "", 0, false and empty
// lists/maps are false; everything else is true.
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() > 0
	case reflect.Ptr, reflect.Interface:
		return !rv.IsNil()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint() != 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() != 0
	}
	return true
}

// HasTemplate reports whether s contains a `${{` opener.
func HasTemplate(s string) bool { return strings.Contains(s, "${{") }

// Value returns the raw value when s is exactly one template (surrounding
// whitespace allowed); otherwise it behaves like Interpolate. A string with
// no templates is returned unchanged.
func Value(s string, env Env) (any, error) {
	if !HasTemplate(s) {
		return s, nil
	}
	segs, err := scan(s)
	if err != nil {
		return nil, err
	}
	if e, ok := singleTemplate(segs); ok {
		return evalExpr(e, env)
	}
	return interpolateSegs(segs, env)
}

// Interpolate replaces every template in s by its formatted value. Numbers
// print without a trailing ".0", booleans as true/false, nil as "". Lists
// and maps cannot be embedded and produce an error.
func Interpolate(s string, env Env) (string, error) {
	if !HasTemplate(s) {
		return s, nil
	}
	segs, err := scan(s)
	if err != nil {
		return "", err
	}
	return interpolateSegs(segs, env)
}

// singleTemplate reports whether segs is exactly one template, ignoring
// whitespace-only literals around it, and returns its expression source.
func singleTemplate(segs []segment) (string, bool) {
	expr := ""
	n := 0
	for _, sg := range segs {
		switch {
		case sg.expr:
			expr = sg.text
			n++
		case strings.TrimSpace(sg.text) != "":
			return "", false
		}
	}
	return expr, n == 1
}

func interpolateSegs(segs []segment, env Env) (string, error) {
	var b strings.Builder
	for _, sg := range segs {
		if !sg.expr {
			b.WriteString(sg.text)
			continue
		}
		v, err := evalExpr(sg.text, env)
		if err != nil {
			return "", err
		}
		str, err := Format(v)
		if err != nil {
			return "", fmt.Errorf("template %q: %w", abbreviate(sg.text), err)
		}
		b.WriteString(str)
	}
	return b.String(), nil
}

// Validate compiles every template in s without evaluating it. Use it at
// recipe parse time to reject syntax errors early.
func Validate(s string) error {
	if !HasTemplate(s) {
		return nil
	}
	segs, err := scan(s)
	if err != nil {
		return err
	}
	for _, sg := range segs {
		if sg.expr {
			if _, err := compile(sg.text); err != nil {
				return err
			}
		}
	}
	return nil
}

// Format renders a scalar for embedding in a string.
func Format(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), nil
	case fmt.Stringer:
		return x.String(), nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10), nil
	case reflect.String:
		return rv.String(), nil
	case reflect.Bool:
		return strconv.FormatBool(rv.Bool()), nil
	case reflect.Slice, reflect.Array:
		return "", fmt.Errorf("cannot embed a list in a string (use join)")
	case reflect.Map, reflect.Struct:
		return "", fmt.Errorf("cannot embed a map in a string")
	}
	return fmt.Sprint(v), nil
}

type segment struct {
	expr       bool
	text       string // literal text, or the expression source (trimmed)
	start, end int    // byte range of the whole `${{ ... }}` in the input
}

// scan splits s into literal and expression segments. The closing `}}` is
// found with a small lexer so string literals and map literals inside an
// expression may contain braces.
func scan(s string) ([]segment, error) {
	var segs []segment
	i := 0
	for i < len(s) {
		j := strings.Index(s[i:], "${{")
		if j < 0 {
			segs = append(segs, segment{text: s[i:]})
			break
		}
		j += i
		if j > i {
			segs = append(segs, segment{text: s[i:j]})
		}
		body := j + 3
		end, err := findClose(s, body)
		if err != nil {
			return nil, err
		}
		segs = append(segs, segment{expr: true, text: strings.TrimSpace(s[body:end]), start: j, end: end + 2})
		i = end + 2
	}
	return segs, nil
}

func findClose(s string, from int) (int, error) {
	depth := 0
	for i := from; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'', '"', '`':
			i++
			for i < len(s) && s[i] != c {
				if s[i] == '\\' && c != '`' {
					i++
				}
				i++
			}
			if i >= len(s) {
				return 0, fmt.Errorf("unterminated string literal in template")
			}
		case '{':
			depth++
		case '}':
			if depth == 0 {
				if i+1 < len(s) && s[i+1] == '}' {
					return i, nil
				}
				return 0, fmt.Errorf("unbalanced '}' in template")
			}
			depth--
		}
	}
	return 0, fmt.Errorf("unterminated template: missing }}")
}

func compile(src string) (*vm.Program, error) {
	if len(src) > MaxExprLen {
		return nil, fmt.Errorf("expression too long (%d > %d bytes)", len(src), MaxExprLen)
	}
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("empty expression")
	}
	if p, ok := progCache.Load(src); ok {
		return p.(*vm.Program), nil
	}
	opts := []xe.Option{
		xe.AllowUndefinedVariables(),
		xe.MaxNodes(maxNodes),
		xe.Patch(nilSafe{}),
	}
	opts = append(opts, helperOptions()...)
	p, err := xe.Compile(src, opts...)
	if err != nil {
		return nil, fmt.Errorf("expression %q: %s", abbreviate(src), firstLine(err.Error()))
	}
	if cacheSize.Load() < maxCacheEntries {
		if _, loaded := progCache.LoadOrStore(src, p); !loaded {
			cacheSize.Add(1)
		}
	}
	return p, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func abbreviate(s string) string {
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}

// listBuiltins take a collection as first argument; nil becomes [].
var listBuiltins = map[string]bool{
	"all": true, "any": true, "one": true, "none": true, "map": true, "filter": true,
	"find": true, "findIndex": true, "findLast": true, "findLastIndex": true,
	"count": true, "sum": true, "groupBy": true, "sortBy": true, "reduce": true,
	"flatten": true, "uniq": true, "reverse": true, "sort": true, "take": true,
	"concat": true, "mean": true, "median": true,
}

// nilSafe rewrites the AST so that recipes never have to care about absent
// facts: member access becomes optional, list builtins accept nil, and
// logical operators operate on truthiness.
type nilSafe struct{}

func truthyCall(n ast.Node) ast.Node {
	return &ast.CallNode{Callee: &ast.IdentifierNode{Value: "truthy"}, Arguments: []ast.Node{n}}
}

func (nilSafe) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.MemberNode:
		if !n.Optional {
			n.Optional = true
			ast.Patch(node, &ast.ChainNode{Node: n})
		}
	case *ast.BuiltinNode:
		if listBuiltins[n.Name] && len(n.Arguments) > 0 {
			if _, isNil := n.Arguments[0].(*ast.NilNode); !isNil {
				n.Arguments[0] = &ast.BinaryNode{Operator: "??", Left: n.Arguments[0], Right: &ast.ArrayNode{}}
			}
		}
	case *ast.BinaryNode:
		if n.Operator == "&&" || n.Operator == "||" || n.Operator == "and" || n.Operator == "or" {
			n.Left = truthyCall(n.Left)
			n.Right = truthyCall(n.Right)
		}
	case *ast.UnaryNode:
		if n.Operator == "!" || n.Operator == "not" {
			n.Node = truthyCall(n.Node)
		}
	case *ast.ConditionalNode:
		n.Cond = truthyCall(n.Cond)
	}
}

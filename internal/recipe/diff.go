package recipe

import (
	"fmt"
	"reflect"
	"strings"
)

// maxChanges bounds the list Diff returns.
const maxChanges = 12

// Diff says in plain words what differs between two versions of a recipe
// that matters to someone about to update an install: the steps that run, the
// options asked for, where it's fetched from, and how it starts. The list is
// short (long ones end in "and N more").
func Diff(old, new *Recipe) []string {
	var out []string
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }

	// Inputs, by name.
	oldIn := map[string]Input{}
	for _, in := range old.Inputs {
		in.Line = 0
		oldIn[in.Name] = in
	}
	newIn := map[string]bool{}
	for _, in := range new.Inputs {
		newIn[in.Name] = true
		in.Line = 0
		o, had := oldIn[in.Name]
		switch {
		case !had:
			add("New option %q (%s). Your install takes its default.", label(in.Label, in.Name), describeDefault(in))
		case !same(o, in):
			add("The option %q changed.", label(in.Label, in.Name))
		}
	}
	for _, in := range old.Inputs {
		if !newIn[in.Name] {
			add("The option %q is gone.", label(in.Label, in.Name))
		}
	}

	out = append(out, diffSteps("Install step", old.Install, new.Install)...)
	var oldU, newU []Step
	if old.Update != nil {
		oldU = old.Update.Steps
	}
	if new.Update != nil {
		newU = new.Update.Steps
	}
	out = append(out, diffSteps("Update step", oldU, newU)...)
	if !same(old.Update, new.Update) && same(oldU, newU) {
		add("How it updates changed.")
	}

	if !same(old.Source, new.Source) {
		add("Where it's downloaded from changed.")
	}
	if old.Binary != new.Binary {
		add("The program it runs is found differently now.")
	}
	if !same(old.Requires, new.Requires) {
		add("What your computer needs for it changed.")
	}
	if !same(old.Launch, new.Launch) {
		add("How it starts changed.")
	}
	if !same(old.Params, new.Params) {
		add("Its list of settings changed.")
	}
	if len(out) > maxChanges {
		more := len(out) - maxChanges
		out = append(out[:maxChanges], fmt.Sprintf("...and %d more changes.", more))
	}
	return out
}

func label(l, name string) string {
	if strings.TrimSpace(l) != "" {
		return l
	}
	return name
}

func describeDefault(in Input) string {
	if in.Default == nil || fmt.Sprint(in.Default) == "" {
		return "no default"
	}
	return fmt.Sprintf("default: %v", in.Default)
}

func diffSteps(kind string, old, new []Step) []string {
	var out []string
	oldBy := map[string]Step{}
	for _, s := range old {
		oldBy[s.Name] = s
	}
	seen := map[string]bool{}
	for _, s := range new {
		seen[s.Name] = true
		o, had := oldBy[s.Name]
		switch {
		case !had:
			out = append(out, fmt.Sprintf("%s %q is new.", kind, s.Name))
		case !same(o, s):
			out = append(out, fmt.Sprintf("%s %q changed.", kind, s.Name))
		}
	}
	for _, s := range old {
		if !seen[s.Name] {
			out = append(out, fmt.Sprintf("%s %q is gone.", kind, s.Name))
		}
	}
	return out
}

// same compares two values by content, ignoring source line numbers.
func same(a, b any) bool {
	return reflect.DeepEqual(stripLines(reflect.ValueOf(a)), stripLines(reflect.ValueOf(b)))
}

// stripLines returns a copy of v with every field called Line zeroed.
func stripLines(v reflect.Value) any {
	if !v.IsValid() {
		return nil
	}
	c := reflect.New(v.Type()).Elem()
	copyZeroLines(c, v)
	return c.Interface()
}

func copyZeroLines(dst, src reflect.Value) {
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			return
		}
		dst.Set(reflect.New(src.Type().Elem()))
		copyZeroLines(dst.Elem(), src.Elem())
	case reflect.Struct:
		for i := 0; i < src.NumField(); i++ {
			f := src.Type().Field(i)
			if !f.IsExported() || f.Name == "Line" {
				continue
			}
			copyZeroLines(dst.Field(i), src.Field(i))
		}
	case reflect.Slice:
		if src.IsNil() {
			return
		}
		dst.Set(reflect.MakeSlice(src.Type(), src.Len(), src.Len()))
		for i := 0; i < src.Len(); i++ {
			copyZeroLines(dst.Index(i), src.Index(i))
		}
	case reflect.Map:
		if src.IsNil() {
			return
		}
		dst.Set(reflect.MakeMapWithSize(src.Type(), src.Len()))
		for _, k := range src.MapKeys() {
			e := reflect.New(src.Type().Elem()).Elem()
			copyZeroLines(e, src.MapIndex(k))
			dst.SetMapIndex(k, e)
		}
	case reflect.Interface:
		if src.IsNil() {
			return
		}
		e := reflect.New(src.Elem().Type()).Elem()
		copyZeroLines(e, src.Elem())
		dst.Set(e)
	default:
		dst.Set(src)
	}
}

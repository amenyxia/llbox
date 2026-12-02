package recipe

import (
	"regexp"
	"strings"

	"github.com/amenyxia/llbox/internal/problem"
)

// Check reports what is wrong with a recipe's text, each problem at its
// line (and column when known), without installing anything.
func Check(data []byte) []problem.Problem {
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}
	_, err := Parse(data)
	if err == nil {
		return nil
	}
	var out []problem.Problem
	for _, pe := range ParseErrors(err) {
		msg := plain(pe)
		out = append(out, problem.Err(pe.Line, pe.Column, msg))
	}
	if len(out) == 0 {
		out = append(out, problem.Err(0, 0, err.Error()))
	}
	return out
}

var (
	unknownFieldRe = regexp.MustCompile(`^unknown field \(allowed: (.*)\)$`)
	badIDRe        = regexp.MustCompile(`^invalid id "[^"]*" \(must match .*\)$`)
)

// plain words for the problems people hit most; anything else keeps its
// message, with the field it is about in front.
func plain(pe *ParseError) string {
	name := pe.Field
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	switch {
	case unknownFieldRe.MatchString(pe.Message) && name != "":
		return `"` + name + `" isn't a setting that goes here. These do: ` + unknownFieldRe.FindStringSubmatch(pe.Message)[1] + "."
	case badIDRe.MatchString(pe.Message):
		return "The id can only have lowercase letters, digits, '.', '_' and '-', up to 64 characters, and starts with a letter or digit."
	case pe.Field != "":
		return pe.Field + ": " + pe.Message
	}
	return pe.Message
}

package sched

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/problem"
)

// CheckPolicy reports what is wrong with a policy document without saving it,
// each problem at its line: YAML that doesn't read, fields that don't exist
// or have the wrong kind of value, and rules that don't make sense. An
// empty document has no problems (it means the defaults).
func CheckPolicy(data []byte) []problem.Problem {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return problem.FromYAMLError(err)
	}
	p := &Policy{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(p); err != nil && !errors.Is(err, io.EOF) {
		return problem.FromYAMLError(err)
	}
	var out []problem.Problem
	for _, e := range problem.Leaves(p.Validate()) {
		msg := e.Error()
		line, col := problem.At(&root, problem.LeadingField(msg))
		out = append(out, problem.Err(line, col, strings.TrimSpace(msg)))
	}
	return out
}

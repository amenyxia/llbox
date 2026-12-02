package problem

import (
	"bytes"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLocate(t *testing.T) {
	src := "groups:\n  chat:\n    members: [a]\nrules:\n  - evict:\n      target: x\n  - idle:\n      after: 1m\nclaims:\n  gpt-4.1:\n    ram: 1\n"
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(src), &root); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"groups":                1,
		"groups.chat":           2,
		"groups.chat.members":   3,
		"rules[0].evict.target": 6,
		"rules[1].idle.after":   8,
		"rules[1]":              7,
		"claims.gpt-4.1.ram":    11,
		"claims.gpt-4.1":        10,
		"groups.nope":           1, // closest parent's key
		"rules[9].x":            4,
		"nothing":               0,
	} {
		line, _ := At(&root, path)
		if path == "nothing" {
			// not found at the top: points at the document's first line
			if line > 1 {
				t.Errorf("%s: line %d", path, line)
			}
			continue
		}
		if line != want {
			t.Errorf("%s: line %d, want %d", path, line, want)
		}
	}
}

func TestFromYAMLError(t *testing.T) {
	var v struct {
		N int `yaml:"n"`
	}
	dec := yaml.NewDecoder(bytes.NewReader([]byte("n: x\nz: 1\n")))
	dec.KnownFields(true)
	probs := FromYAMLError(dec.Decode(&v))
	if len(probs) != 2 || probs[0].Line != 1 || probs[1].Line != 2 {
		t.Fatalf("%+v", probs)
	}
	if probs[1].Message != `"z" isn't a setting that goes here` {
		t.Errorf("message: %q", probs[1].Message)
	}
}

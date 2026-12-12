// Package action implements typed, parameterized recipe actions: parsing the
// recipe's `actions:` block, coercing user inputs, and running http, exec,
// builtin and sequence steps.
//
// Security model: exec steps are argv-only (every element templated
// separately, never a shell); http steps consult Host.AllowURL before every
// request and every redirect hop; exec consults Host.AllowExec; all captured
// output is bounded.
package action

import (
	"context"
	"net/url"
	"time"
)

// Input is one declared action input.
type Input struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Label    string   `json:"label,omitempty"`
	Help     string   `json:"help,omitempty"`
	Default  any      `json:"default,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Step     *float64 `json:"step,omitempty"`
	Options  []Option `json:"options,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// Option is one choice of a choice input.
type Option struct {
	Value any    `json:"value"`
	Label string `json:"label,omitempty"`
}

// HTTP is an http step.
type HTTP struct {
	Method, URL string
	Headers     map[string]string
	JSON        any // template tree; nil when absent
	Body        string
	Timeout     time.Duration
	Expect      []int
}

// Exec is an exec step: argv only, never a shell.
type Exec struct {
	Argv    []string
	Dir     string
	Env     map[string]string
	Timeout time.Duration
}

// Builtin invokes a node builtin (load, unload, restart, free, stop,
// profile.set, ...) through Host.Builtin.
type Builtin struct {
	Name string
	Args map[string]string
}

// Step is one operation; exactly one field is set.
type Step struct {
	HTTP     *HTTP
	Exec     *Exec
	Builtin  *Builtin
	Sequence []string
}

// Probe is a step plus the rule that turns its output into on/off.
type Probe struct {
	Step
	Match, Path, Equals string
}

// Action is one parsed recipe action.
type Action struct {
	Name, Label, Icon, Help string
	Tone                    string // ok | bad | warn | accent | neutral | ""
	Type                    string // button | toggle
	Confirm                 string // "" = no confirmation
	Output                  string // toast | log | json | table
	Hidden                  bool
	Inputs                  []Input
	Step                    Step   // buttons
	State                   *Probe // toggles
	On, Off                 *Step  // toggles
}

// Find returns the action called name, or nil.
func Find(list []Action, name string) *Action {
	for i := range list {
		if list[i].Name == name {
			return &list[i]
		}
	}
	return nil
}

// ParseError lists every problem found in an actions block.
type ParseError struct{ Problems []string }

// Error implements error.
func (e *ParseError) Error() string {
	switch len(e.Problems) {
	case 0:
		return "invalid actions"
	case 1:
		return "actions: " + e.Problems[0]
	}
	s := "actions: " + itoa(len(e.Problems)) + " problems:"
	for _, p := range e.Problems {
		s += "\n  " + p
	}
	return s
}

// InputError reports a bad user-supplied input.
type InputError struct{ Field, Message string }

// Error implements error.
func (e *InputError) Error() string {
	if e.Field == "" {
		return "input: " + e.Message
	}
	return "input " + e.Field + ": " + e.Message
}

// Host performs builtins and policy checks for the runner (provided by the node).
type Host interface {
	Builtin(ctx context.Context, b Builtin) (string, error) // returns a short message
	AllowURL(u *url.URL) error                              // http targets: own instance, or declared hosts
	AllowExec(argv []string) error                          // e.g. refuses "sudo" unless approved
}

// Result is the outcome of running an action.
type Result struct {
	Output string `json:"output"`           // the action's output kind
	Text   string `json:"text"`             // toast message / log text (bounded at 1 MiB, tail kept)
	JSON   any    `json:"json,omitempty"`   // parsed http JSON response (json/table outputs)
	Status int    `json:"status,omitempty"` // http status
}

const (
	maxTextBytes  = 1 << 20 // Result.Text bound (tail kept)
	maxFetchBytes = 4 << 20 // http body / exec stdout bound for Fetch
	maxLineBytes  = 8192
	maxProblems   = 50
	maxJSONDepth  = 32
	maxSeqDepth   = 16

	defaultHTTPTimeout = 30 * time.Second
	maxHTTPTimeout     = 10 * time.Minute
	defaultExecTimeout = 60 * time.Second
	maxExecTimeout     = time.Hour
	maxRedirects       = 5
)

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

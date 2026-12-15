// Package recipe parses llbox recipes (strict YAML), resolves their inputs
// against hardware facts, plans installs and maps launch parameters to argv.
//
// Everything here is pure: no process is started and no file is touched.
// Expressions come from internal/expr and see the detect facts (see
// detect.Facts.Env), plus `inputs.<name>`, `install_dir`, `binary`, `port`,
// `model` depending on the phase.
package recipe

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Recipe is a parsed recipe document.
type Recipe struct {
	Format      int
	ID          string
	Name        string
	Version     string
	Kind        string // runner | service
	Description string
	Homepage    string
	Inputs      []Input // declaration order (YAML mapping order)
	Requires    []Requirement
	Source      []Source
	Install     []Step
	Update      *Update
	Binary      string
	Launch      Launch
	Params      *ParamsSpec
	Lifecycle   Lifecycle

	Provides    []Provide    // protocols a runner serves through the gateway
	Mount       *Mount       // web UI / API path a service exposes on the gateway
	ConfigFiles []ConfigFile // declared configuration files editable via the API

	// Later-phase sections, kept as raw YAML (zero Node when absent).
	Actions, Panels, Metrics yaml.Node

	Raw []byte // original bytes
}

// Input is one user-facing recipe input (rendered as a form field).
type Input struct {
	Name        string
	Type        string // choice | bool | number | text | path | devices | secret
	Label, Help string
	Default     any // literal or "${{ }}" string
	Options     []Option
	Min, Max    *float64
	Step        *float64
	Advanced    bool
	When        string // show condition; hidden inputs keep their default
	Line        int    // source line, for diagnostics
}

// Option is one choice of a choice input.
type Option struct {
	Value       any
	Label, When string
}

// Requirement is a precondition checked at plan time.
type Requirement struct {
	Check string `json:"check"`
	Fix   string `json:"fix"`
	Line  int    `json:"-"`
}

// Source says where install content comes from; exactly one of Git/Release.
type Source struct {
	When    string         `json:"-"`
	Git     *GitSource     `json:"git,omitempty"`
	Release *ReleaseSource `json:"release,omitempty"`
}

// GitSource clones Repo at Ref.
type GitSource struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
}

// ReleaseSource downloads GitHub release assets. An empty Tag means the
// newest release that has matching assets. Asset is a template that yields
// one glob or a list of globs (every one must match, e.g. a binary archive
// plus a runtime archive); after planning, Assets holds the resolved globs.
type ReleaseSource struct {
	GitHub string   `json:"github"`
	Tag    string   `json:"tag,omitempty"`
	Asset  string   `json:"-"`
	Assets []string `json:"assets"`
}

// Step is one install/update step.
type Step struct {
	Name     string
	When     string
	Run      []Arg
	Shell    bool // Run is a single script string for sh -c / cmd /c
	Env      map[string]string
	Dir      string // relative to the install dir; default "."
	Progress *Progress
}

// Arg is one argv entry or a conditional group of entries. A plain string is
// Values=[s]; {arg: x, when: w} and {args: [...], when: w} fill When.
type Arg struct {
	Values []string
	When   string
}

// Progress extracts a 0-100 progress value from step output.
type Progress struct{ Regex string }

// Update describes how an installed recipe is updated.
type Update struct {
	Reuse string // "install" to run the install steps again
	Pull  bool   // refresh the source (git pull / newest release) first
	Steps []Step // extra steps after the reused ones
}

// Launch describes how the service/runner process is started.
type Launch struct {
	Run          []Arg
	Env          map[string]string
	Params       ParamStyle
	Health       Health
	ReadyTimeout time.Duration // default 10m
}

// ParamStyle controls how user parameters become argv.
type ParamStyle struct {
	Style      string            // gnu (default) | single-dash | equals
	Rename     map[string]string // key -> literal flag text, e.g. model: -m
	Positional []string          // keys emitted as bare values after flags, in this order
}

// Health is the readiness probe.
type Health struct {
	HTTP   string // URL template; empty means no probe
	Expect int    // expected status; default 200
}

// Provide is one protocol a runner speaks (DESIGN §8).
type Provide struct {
	Protocol string   // openai | anthropic
	Features []string // chat, completions, embeddings, rerank, ... (informational)
}

// Mount exposes an install under a gateway path (DESIGN §8).
type Mount struct {
	Path      string // top-level path segment, e.g. "comfyui"
	Upstream  string // URL template; default http://127.0.0.1:${{ port }}
	WebSocket bool
	UI        string // prefix | subdomain | none (API only); default prefix
}

// ReservedMounts are gateway paths that can't be mount names.
var ReservedMounts = map[string]bool{"v1": true, "anthropic": true, "s": true, "mcp": true, "_llbox": true, "health": true}

// ConfigFile declares a configuration file exposed for editing via the API.
type ConfigFile struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// ParamsSpec points at the parameter catalog and discovery command.
type ParamsSpec struct {
	Catalog  string
	Discover []Arg
}

// Lifecycle configures eviction and in-process model switching (DESIGN §7).
type Lifecycle struct {
	Mode       string    // per_model (default) | shared (one process, switches models in-process)
	Prefer     string    // free | stop (default stop)
	MultiModel bool      // true when one shared process can hold multiple loaded models at once
	Load       yaml.Node // optional action to load/switch a model into a running process
	Unload     yaml.Node // optional action to unload a model without stopping the process
	Free       yaml.Node // action definition to release memory while keeping the process; may be zero
	Cleanup    yaml.Node // post-stop cleanup hook; may be zero
	Stop       StopSpec
}

// SupportsHotSwitch reports whether this recipe runs a shared process that
// switches models in-process (either natively via mode: shared, or via
// an explicit lifecycle.load action).
func (l Lifecycle) SupportsHotSwitch() bool { return l.Mode == "shared" || l.Load.Kind != 0 }

// StopSpec says how to stop the process.
type StopSpec struct {
	Signal string        // TERM | INT | KILL (default TERM)
	Grace  time.Duration // default 10s
}

// Hash returns the hex sha256 of the recipe's original bytes.
func (r *Recipe) Hash() string {
	sum := sha256.Sum256(r.Raw)
	return hex.EncodeToString(sum[:])
}

// ParseError is a located problem in a recipe. Parse and ResolveInputs join
// several of them with errors.Join; use errors.As or ParseErrors to inspect.
type ParseError struct {
	Line    int    // 1-based; 0 when unknown
	Column  int    // 1-based; 0 when unknown
	Field   string // dotted path, e.g. "install[1].run[2]"
	Message string
}

func (e *ParseError) Error() string {
	var b strings.Builder
	if e.Line > 0 {
		fmt.Fprintf(&b, "line %d: ", e.Line)
	}
	if e.Field != "" {
		b.WriteString(e.Field)
		b.WriteString(": ")
	}
	b.WriteString(e.Message)
	return b.String()
}

// ParseErrors flattens an error (possibly an errors.Join tree) into its
// *ParseError leaves.
func ParseErrors(err error) []*ParseError {
	var out []*ParseError
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		if pe, ok := e.(*ParseError); ok {
			out = append(out, pe)
			return
		}
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, c := range j.Unwrap() {
				walk(c)
			}
			return
		}
		if u := unwrapOne(e); u != nil {
			walk(u)
		}
	}
	walk(err)
	return out
}

func unwrapOne(e error) error {
	if u, ok := e.(interface{ Unwrap() error }); ok {
		return u.Unwrap()
	}
	return nil
}

var errEOF = io.EOF

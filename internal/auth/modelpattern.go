package auth

import (
	"path"
	"regexp"
	"strings"
	"sync"
)

// Model patterns (DESIGN §12.3). A pattern is a glob (path.Match syntax) or,
// with a "re:" prefix, an anchored RE2 regular expression. It may start with
// a computer prefix and a colon ("d:qwen-*"): then it allows the model only
// on that computer. Whether the part before the first colon is a computer
// prefix depends on which prefixes exist, so matching is told (see
// AllowsModelOn); "qwen3:8b" is a plain name unless a computer is called
// "qwen3".

// ModelPatternPrefix marks a regular expression.
const ModelPatternPrefix = "re:"

type modelPattern struct {
	re    bool
	body  string         // the pattern without "re:"
	whole *regexp.Regexp // re: the whole body, anchored
	head  string         // a literal computer prefix before the first colon, or ""
	rest  string         // body after "head:"
	restR *regexp.Regexp // re: rest, anchored
}

var (
	patternMu    sync.Mutex
	patternCache = map[string]*modelPattern{}
)

const maxCachedPatterns = 4096

// literalPrefix reports whether s can be a computer prefix.
func literalPrefix(s string) bool {
	if s == "" || len(s) > 8 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// ValidPrefix reports whether s is usable as a computer prefix:
// 1-8 characters from a-z and 0-9.
func ValidPrefix(s string) bool { return literalPrefix(s) }

func anchored(expr string) (*regexp.Regexp, error) { return regexp.Compile("^(?:" + expr + ")$") }

func compilePattern(raw string) (*modelPattern, error) {
	p := &modelPattern{body: raw}
	if b, ok := strings.CutPrefix(raw, ModelPatternPrefix); ok {
		p.re, p.body = true, b
		if p.body == "" {
			return nil, errEmptyRegex
		}
		var err error
		if p.whole, err = anchored(p.body); err != nil {
			return nil, err
		}
	} else if _, err := path.Match(raw, ""); err != nil {
		return nil, err
	}
	if i := strings.IndexByte(p.body, ':'); i > 0 && literalPrefix(p.body[:i]) {
		p.head, p.rest = p.body[:i], p.body[i+1:]
		if p.re {
			var err error
			if p.restR, err = anchored(p.rest); err != nil {
				p.head = "" // not a prefixed pattern after all; whole is valid
			}
		} else if _, err := path.Match(p.rest, ""); err != nil {
			p.head = ""
		}
	}
	return p, nil
}

type patternError string

func (e patternError) Error() string { return string(e) }

const errEmptyRegex = patternError("empty regular expression")

func cachedPattern(raw string) *modelPattern {
	patternMu.Lock()
	defer patternMu.Unlock()
	if p, ok := patternCache[raw]; ok {
		return p
	}
	p, err := compilePattern(raw)
	if err != nil {
		p = nil // an invalid pattern matches nothing
	}
	if len(patternCache) >= maxCachedPatterns {
		clear(patternCache)
	}
	patternCache[raw] = p
	return p
}

func (p *modelPattern) matchBody(model string, rest bool) bool {
	switch {
	case p.re && rest:
		return p.restR.MatchString(model)
	case p.re:
		return p.whole.MatchString(model)
	case rest:
		ok, err := path.Match(p.rest, model)
		return err == nil && ok
	}
	ok, err := path.Match(p.body, model)
	return err == nil && ok
}

// matches reports whether the pattern allows model on a computer whose
// prefix is computer. known says whether a string is some computer's
// prefix.
func (p *modelPattern) matches(known func(string) bool, computer, model string) bool {
	if p == nil {
		return false
	}
	if !p.re && p.body == "*" {
		return true
	}
	if p.head != "" && known != nil && known(p.head) {
		return computer == p.head && p.matchBody(model, true)
	}
	return p.matchBody(model, false)
}

// validateModelPattern checks a model pattern and says what is wrong with it
// in plain words.
func validateModelPattern(raw string) error {
	if _, err := compilePattern(raw); err != nil {
		if strings.HasPrefix(raw, ModelPatternPrefix) {
			return &ValidationError{"grants.models", "the regular expression " + quote(raw) + " isn't valid: " + cleanRegexError(err)}
		}
		return &ValidationError{"grants.models", "invalid pattern " + quote(raw)}
	}
	return nil
}

func cleanRegexError(err error) string {
	s := err.Error()
	s = strings.TrimPrefix(s, "error parsing regexp: ")
	return s
}

// CheckModelPatterns validates a list of model patterns.
func CheckModelPatterns(patterns []string) error {
	for _, p := range patterns {
		if p == "" || len(p) > maxGrantEntryLen {
			return &ValidationError{"grants.models", "patterns must be 1-128 characters"}
		}
		if err := validateModelPattern(p); err != nil {
			return err
		}
	}
	return nil
}

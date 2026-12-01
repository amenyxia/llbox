// Package prompt asks plain questions on a terminal: a line with a default,
// a numbered list, a yes/no. It reads and writes through io interfaces so
// it can be scripted in tests. No full-screen UI: it works over SSH.
package prompt

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrNoInput means the input ended before an answer was given.
var ErrNoInput = errors.New("no answer (input ended)")

// P asks questions.
type P struct {
	in  *bufio.Reader
	out io.Writer
}

// New returns a prompter reading answers from in and writing to out.
func New(in io.Reader, out io.Writer) *P {
	return &P{in: bufio.NewReader(in), out: out}
}

// line reads one trimmed line. A last line without a newline still counts.
func (p *P) line() (string, error) {
	s, err := p.in.ReadString('\n')
	if err != nil && s == "" {
		if errors.Is(err, io.EOF) {
			return "", ErrNoInput
		}
		return "", err
	}
	return strings.TrimSpace(s), nil
}

// Ask asks for a line of text; an empty answer gives def.
func (p *P) Ask(question, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(p.out, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(p.out, "%s: ", question)
	}
	s, err := p.line()
	if err != nil {
		return "", err
	}
	if s == "" {
		return def, nil
	}
	return s, nil
}

// Choose shows options as a numbered list and returns the index picked (an
// empty answer gives def, an index into options). It asks again on a
// number that is out of range.
func (p *P) Choose(question string, options []string, def int) (int, error) {
	if len(options) == 0 {
		return 0, errors.New("nothing to choose from")
	}
	if def < 0 || def >= len(options) {
		def = 0
	}
	fmt.Fprintln(p.out, question)
	for i, o := range options {
		fmt.Fprintf(p.out, "  %d) %s\n", i+1, o)
	}
	for {
		fmt.Fprintf(p.out, "Choose 1-%d [%d]: ", len(options), def+1)
		s, err := p.line()
		if err != nil {
			return 0, err
		}
		if s == "" {
			return def, nil
		}
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
		fmt.Fprintf(p.out, "Please type a number from 1 to %d.\n", len(options))
	}
}

// Confirm asks a yes/no question; an empty answer gives def.
func (p *P) Confirm(question string, def bool) (bool, error) {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	for {
		fmt.Fprintf(p.out, "%s %s ", question, hint)
		s, err := p.line()
		if err != nil {
			return false, err
		}
		switch strings.ToLower(s) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(p.out, "Please answer yes or no.")
	}
}

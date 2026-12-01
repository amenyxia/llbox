package params

import (
	"regexp"
	"strconv"
	"strings"
)

// descColumn is where llama.cpp starts the description column. Option names
// that overflow it put the whole description on following lines instead.
const descColumn = 40

var (
	reDefault  = regexp.MustCompile(`\(default: ([^)]*)\)`)
	reEnv      = regexp.MustCompile(`\s*\(env: [^)]*\)`)
	reMoreInfo = regexp.MustCompile(`\s*\[\((?:more info|card)\)\]\([^)]*\)`)
	reAllowed  = regexp.MustCompile(`allowed values: ([A-Za-z0-9_.+, -]+?)(?:\s*\(default|\s*$)`)
	reRange    = regexp.MustCompile(`^<(\d+)\.\.\.(\d+)>$`)
)

// helpEntry is one raw option from --help before type guessing.
type helpEntry struct {
	names  []string // dashless, in help order, including negations
	pos    []bool   // pos[i] is false for --no-X style negations
	long   []bool   // long[i] is true when the name was written with two dashes
	meta   string   // value placeholder, "" for a plain flag
	desc   string   // joined description
	hidden bool     // not a setting (help, version, removed flags, ...)
}

// nonSettings are options that act and exit rather than configure anything.
var nonSettings = map[string]bool{
	"help": true, "usage": true, "version": true, "cache-list": true,
	"completion-bash": true, "list-devices": true,
}

// parseEntries splits --help text into raw entries. llama.cpp prints GNU-style
// tables: a header line with comma-separated names and an optional value
// placeholder, then a description that either shares the line (at a fixed
// column) or continues on indented lines.
func parseEntries(out string) []helpEntry {
	var entries []helpEntry
	var cur *helpEntry
	var desc []string
	flush := func() {
		if cur != nil {
			cur.desc = tidyDesc(strings.Join(desc, " "))
			entries = append(entries, *cur)
		}
		cur, desc = nil, nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		switch {
		case strings.HasPrefix(line, "-----"):
			flush()
		case strings.HasPrefix(line, "-"):
			flush()
			head, rest := splitHeader(line)
			e, ok := parseHeader(head)
			if !ok {
				continue
			}
			cur = &e
			if rest != "" {
				desc = append(desc, rest)
			}
		case cur != nil && strings.TrimSpace(line) != "":
			desc = append(desc, strings.TrimSpace(line))
		}
	}
	flush()
	return entries
}

// splitHeader separates the names part from an inline description.
func splitHeader(line string) (head, rest string) {
	if len(line) > descColumn && line[descColumn-1] == ' ' && line[descColumn] != ' ' {
		return strings.TrimRight(line[:descColumn], " "), strings.TrimSpace(line[descColumn:])
	}
	return line, ""
}

func parseHeader(head string) (helpEntry, bool) {
	var e helpEntry
	for _, seg := range strings.Split(head, ", ") {
		seg = strings.TrimSpace(seg)
		if !strings.HasPrefix(seg, "-") {
			// A placeholder that happened to contain ", ": keep it with the metavar.
			e.meta = strings.TrimSpace(e.meta + " " + seg)
			continue
		}
		name, meta, _ := strings.Cut(seg, " ")
		name = strings.TrimLeft(name, "-")
		if name == "" {
			continue
		}
		e.names = append(e.names, name)
		e.long = append(e.long, strings.HasPrefix(seg, "--"))
		if m := strings.TrimSpace(meta); m != "" {
			e.meta = m
		}
	}
	if len(e.names) == 0 {
		return e, false
	}
	e.pos = markNegations(e.names)
	return e, true
}

// markNegations flags names that switch a boolean off ("no-perf", and short
// forms such as "nkvo" that sit right before a "no-*" long name). Aliasing
// those to the positive key would invert their meaning, so they are dropped
// from aliases. If every name looks negative (--no-host) they all stay.
func markNegations(names []string) []bool {
	pos := make([]bool, len(names))
	anyPos := false
	for i, n := range names {
		neg := strings.HasPrefix(n, "no-")
		if !neg && i+1 < len(names) && !strings.HasPrefix(n, "no-") &&
			strings.HasPrefix(names[i+1], "no-") && len(n) <= 5 && strings.HasPrefix(n, "n") && i > 0 {
			neg = true
		}
		pos[i] = !neg
		anyPos = anyPos || !neg
	}
	if !anyPos {
		for i := range pos {
			pos[i] = true
		}
	}
	return pos
}

// tidyDesc drops env hints and link noise and collapses whitespace.
func tidyDesc(s string) string {
	s = reEnv.ReplaceAllString(s, "")
	s = reMoreInfo.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

// ParseHelp extracts flags from an engine's --help output (GNU style:
// "-c, --ctx-size N   size of the prompt context (default: 4096)").
//
// Type is guessed from the value placeholder: none means bool; N/INT means int
// (float when the documented default has a decimal point); F/FLOAT/P/L/SCALE
// mean float; "{a,b}" or "[a|b]" placeholders and "allowed values:" lists mean
// choice; FNAME/FILE/PATH/DIR mean path; anything else is string. The first
// long name becomes the key and every other positive spelling an alias.
// Negated spellings (--no-X) are not aliases because they would invert the
// value. Entries that are not settings (help, version, removed flags) are
// skipped. All results have Discovered set.
func ParseHelp(out string) []Param {
	var res []Param
	seen := map[string]bool{}
	for _, e := range parseEntries(out) {
		if p, ok := e.param(); ok && !seen[p.Key] {
			seen[p.Key] = true
			res = append(res, p)
		}
	}
	return res
}

func (e helpEntry) param() (Param, bool) {
	if strings.Contains(e.desc, "the argument has been removed") {
		return Param{}, false
	}
	var names []string
	for i, n := range e.names {
		if e.pos[i] {
			names = append(names, n)
		}
	}
	for _, n := range names {
		if nonSettings[n] {
			return Param{}, false
		}
	}
	if len(names) == 0 {
		return Param{}, false
	}
	key := names[0]
	for i, n := range e.names {
		if e.pos[i] && e.long[i] {
			key = n
			break
		}
	}
	p := Param{Key: key, Label: key, Help: e.desc, Discovered: true, Group: GroupAdvanced}
	for _, n := range names {
		if n != key {
			p.Aliases = append(p.Aliases, n)
		}
	}
	p.guessType(e.meta)
	if m := reDefault.FindStringSubmatch(e.desc); m != nil {
		p.Default = parseDefault(p.Type, m[1], p.Options)
	}
	return p, true
}

func (p *Param) guessType(meta string) {
	m := strings.TrimSpace(meta)
	p.Type = TypeString
	switch {
	case m == "":
		p.Type = TypeBool
		return
	case strings.HasPrefix(m, "{") && strings.HasSuffix(m, "}"):
		p.setOptions(strings.Split(m[1:len(m)-1], ","))
		return
	case strings.HasPrefix(m, "[") && strings.HasSuffix(m, "]") && strings.Contains(m, "|"):
		p.setOptions(strings.Split(m[1:len(m)-1], "|"))
		return
	}
	if sm := reRange.FindStringSubmatch(m); sm != nil {
		lo, _ := strconv.ParseFloat(sm[1], 64)
		hi, _ := strconv.ParseFloat(sm[2], 64)
		p.Type, p.Min, p.Max = TypeInt, &lo, &hi
		return
	}
	if strings.HasPrefix(m, "<") && strings.HasSuffix(m, ">") && strings.Contains(m, "|") &&
		!strings.ContainsAny(m, " ,") {
		vals := strings.Split(m[1:len(m)-1], "|")
		if allDigits(vals) {
			lo, hi := 0.0, float64(len(vals)-1)
			p.Type, p.Min, p.Max = TypeInt, &lo, &hi
			return
		}
		p.setOptions(vals)
		return
	}
	if am := reAllowed.FindStringSubmatch(p.Help); am != nil {
		var vals []string
		for _, v := range strings.Split(am[1], ",") {
			vals = append(vals, strings.TrimSpace(v))
		}
		p.setOptions(vals)
		return
	}
	switch m {
	case "N", "INT":
		p.Type = TypeInt
		if d := reDefault.FindStringSubmatch(p.Help); d != nil && strings.Contains(firstField(d[1]), ".") {
			p.Type = TypeFloat
		}
	case "F", "FLOAT", "P", "L", "SCALE":
		p.Type = TypeFloat
	case "FNAME", "FILE", "PATH", "DIR":
		p.Type = TypePath
	}
}

func (p *Param) setOptions(vals []string) {
	p.Type = TypeChoice
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			p.Options = append(p.Options, Option{Value: v, Label: v})
		}
	}
	if len(p.Options) == 0 {
		p.Type = TypeString
	}
}

func allDigits(vals []string) bool {
	for _, v := range vals {
		if _, err := strconv.Atoi(v); err != nil {
			return false
		}
	}
	return len(vals) > 0
}

func firstField(s string) string {
	s, _, _ = strings.Cut(s, ",")
	return strings.Trim(strings.TrimSpace(s), `"'`)
}

// parseDefault converts the text of "(default: x, ...)" to the param's type,
// returning nil when it is not a literal value (e.g. "same as --threads").
func parseDefault(typ, raw string, opts []Option) any {
	s := firstField(raw)
	switch typ {
	case TypeBool:
		switch strings.ToLower(s) {
		case "true", "enabled", "on":
			return true
		case "false", "disabled", "off":
			return false
		}
	case TypeInt:
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
	case TypeFloat:
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	case TypeChoice:
		for _, o := range opts {
			if o.Value == s {
				return s
			}
		}
	case TypeString, TypePath:
		if s != "" && s != "unused" && s != "none" && s != "disabled" && !strings.HasPrefix(s, "same as") {
			return s
		}
	}
	return nil
}

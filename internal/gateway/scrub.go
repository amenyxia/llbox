package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// Engines often echo the model's file path as its name (llama-server's
// "model" field without --alias, for one). That leaks the owner's
// directory layout — usually including their user name — to every API
// client, so model responses are scrubbed: the path becomes the llbox
// model id.

// scrubPairs returns old→new replacements for a model file path as it can
// appear inside JSON strings.
func scrubPairs(path, id string) [][2][]byte {
	if path == "" || id == "" {
		return nil
	}
	esc := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b[1 : len(b)-1])
	}
	p, n := esc(path), esc(id)
	pairs := [][2][]byte{{[]byte(p), []byte(n)}}
	if strings.Contains(p, "/") {
		pairs = append(pairs, [2][]byte{[]byte(strings.ReplaceAll(p, "/", `\/`)), []byte(n)})
	}
	return pairs
}

// scrubber replaces byte strings in a stream. It holds back only a tail
// that could be the start of a match, so streamed events are not delayed.
type scrubber struct {
	src   io.ReadCloser
	pairs [][2][]byte
	pend  []byte // unprocessed input (a possible partial match)
	out   []byte // processed output not yet returned
	buf   []byte // reusable read buffer
	err   error
}

func newScrubber(src io.ReadCloser, pairs [][2][]byte) io.ReadCloser {
	if len(pairs) == 0 {
		return src
	}
	return &scrubber{src: src, pairs: pairs, buf: make([]byte, 32<<10)}
}

func (s *scrubber) Read(p []byte) (int, error) {
	for len(s.out) == 0 {
		if s.err != nil {
			if len(s.pend) > 0 {
				s.out, s.pend = s.process(s.pend, true)
				break
			}
			return 0, s.err
		}
		n, err := s.src.Read(s.buf)
		s.err = err
		s.pend = append(s.pend, s.buf[:n]...)
		var rest []byte
		s.out, rest = s.process(s.pend, false)
		// Only unprocessed input is held back, so replacement text is never
		// scanned again and the output doesn't depend on read sizes.
		s.pend = append(s.pend[:0:0], rest...)
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

// process replaces matches in raw, scanning left to right. Unless final, it
// stops at the first position where a match could still begin once more
// input arrives and returns the input from there as rest.
func (s *scrubber) process(raw []byte, final bool) (out, rest []byte) {
	out = make([]byte, 0, len(raw))
	for i := 0; i < len(raw); {
		matched, partial := false, false
		for _, pr := range s.pairs {
			old := pr[0]
			if bytes.HasPrefix(raw[i:], old) {
				out = append(out, pr[1]...)
				i += len(old)
				matched = true
				break
			}
			if !final && len(raw)-i < len(old) && bytes.HasPrefix(old, raw[i:]) {
				partial = true
			}
		}
		if matched {
			continue
		}
		if partial {
			return out, raw[i:]
		}
		// Copy up to the next byte that could start a match.
		j := i + 1
		for j < len(raw) && !s.starts(raw[j]) {
			j++
		}
		out = append(out, raw[i:j]...)
		i = j
	}
	return out, nil
}

func (s *scrubber) starts(c byte) bool {
	for _, pr := range s.pairs {
		if pr[0][0] == c {
			return true
		}
	}
	return false
}

func (s *scrubber) Close() error { return s.src.Close() }

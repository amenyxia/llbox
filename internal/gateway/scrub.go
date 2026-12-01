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
	err   error
}

func newScrubber(src io.ReadCloser, pairs [][2][]byte) io.ReadCloser {
	if len(pairs) == 0 {
		return src
	}
	return &scrubber{src: src, pairs: pairs}
}

func (s *scrubber) Read(p []byte) (int, error) {
	for len(s.out) == 0 {
		if s.err != nil {
			if len(s.pend) > 0 {
				s.out, s.pend = s.replace(s.pend), nil
				break
			}
			return 0, s.err
		}
		buf := make([]byte, 32<<10)
		n, err := s.src.Read(buf)
		s.err = err
		s.pend = append(s.pend, buf[:n]...)
		data := s.replace(s.pend)
		keep := s.partialTail(data)
		s.out = append(s.out, data[:len(data)-keep]...)
		s.pend = append(s.pend[:0], data[len(data)-keep:]...)
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

func (s *scrubber) replace(b []byte) []byte {
	for _, pr := range s.pairs {
		if bytes.Contains(b, pr[0]) {
			b = bytes.ReplaceAll(b, pr[0], pr[1])
		}
	}
	return b
}

// partialTail is the length of the longest suffix of b that is a proper
// prefix of some search string.
func (s *scrubber) partialTail(b []byte) int {
	best := 0
	for _, pr := range s.pairs {
		old := pr[0]
		for k := min(len(old)-1, len(b)); k > best; k-- {
			if bytes.Equal(b[len(b)-k:], old[:k]) {
				best = k
				break
			}
		}
	}
	return best
}

func (s *scrubber) Close() error { return s.src.Close() }

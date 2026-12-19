package protocol

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	maxBodyParse  = 8 << 20               // non-stream bodies larger than this pass through unparsed
	maxSSELine    = 4 << 20               // longer SSE lines are skipped, not buffered
	minRateWindow = 10 * time.Millisecond // minimum elapsed span for wall-clock tok/s derivation
)

// Stats is what a response revealed.
//
// TokensIn is the whole prompt: for anthropic it is input_tokens plus cache
// reads and writes (Anthropic reports those separately), so both protocols
// mean the same thing. CachedIn is the cache-hit part of it.
type Stats struct {
	TokensIn, TokensOut     int64
	CachedIn                int64
	TTFT                    time.Duration // first content chunk (streams); total time otherwise
	Duration                time.Duration // start -> end of body
	PromptPerSec, GenPerSec float64
	Error                   string // upstream error message, if any
}

// nowFn is the clock; tests replace it.
var nowFn = time.Now

// Tap wraps an upstream response body. Bytes are passed through unchanged and
// immediately; parsing is a side effect on the same bytes and never delays a
// Read. done is called exactly once, when the body hits EOF, errors, or is
// closed early. start is when the upstream request was sent.
func Tap(protocol string, stream bool, status int, body io.ReadCloser, start time.Time, done func(Stats)) io.ReadCloser {
	if body == nil {
		body = io.NopCloser(strings.NewReader(""))
	}
	t := &tap{
		body: body, start: start, done: done, protocol: protocol,
		sse: stream && status < 400, failed: status >= 400,
	}
	return t
}

type tap struct {
	body     io.ReadCloser
	start    time.Time
	done     func(Stats)
	protocol string
	sse      bool
	failed   bool

	mu            sync.Mutex
	finished      bool
	line          []byte // partial SSE line
	skipping      bool   // inside an oversized line
	buf           []byte // non-stream body
	overflow      bool
	ttftAt        time.Time
	lastContentAt time.Time
	contentChunks int
	acc           acc
}

func (t *tap) Read(p []byte) (int, error) {
	n, err := t.body.Read(p)
	if n > 0 {
		t.mu.Lock()
		if !t.finished {
			t.feed(p[:n])
		}
		t.mu.Unlock()
	}
	if err != nil {
		t.finish()
	}
	return n, err
}

func (t *tap) Close() error {
	err := t.body.Close()
	t.finish()
	return err
}

func (t *tap) feed(b []byte) {
	if !t.sse {
		if t.overflow {
			return
		}
		if len(t.buf)+len(b) > maxBodyParse {
			t.overflow, t.buf = true, nil
			return
		}
		t.buf = append(t.buf, b...)
		return
	}
	now := time.Time{}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			if !t.skipping {
				if len(t.line)+len(b) > maxSSELine {
					t.skipping, t.line = true, t.line[:0]
				} else {
					t.line = append(t.line, b...)
				}
			}
			return
		}
		chunk := b[:i]
		b = b[i+1:]
		if t.skipping {
			t.skipping = false
			continue
		}
		if len(t.line) > 0 {
			t.line = append(t.line, chunk...)
			chunk = t.line
		}
		if now.IsZero() {
			now = nowFn()
		}
		t.sseLine(chunk, now)
		t.line = t.line[:0]
	}
}

func (t *tap) sseLine(l []byte, now time.Time) {
	l = bytes.TrimSuffix(l, []byte("\r"))
	rest, ok := bytes.CutPrefix(l, []byte("data:"))
	if !ok {
		return
	}
	rest = bytes.TrimSpace(rest)
	if len(rest) == 0 || rest[0] != '{' {
		return // [DONE], keep-alives, junk
	}
	if t.acc.add(rest) {
		if t.ttftAt.IsZero() {
			t.ttftAt = now
		}
		t.lastContentAt = now
		t.contentChunks++
	}
}

func (t *tap) finish() {
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.finished = true
	end := nowFn()
	if t.sse {
		if len(t.line) > 0 && !t.skipping {
			t.sseLine(t.line, end)
		}
	} else if !t.overflow {
		t.acc.addBody(t.buf)
		if t.failed && t.acc.err == "" {
			t.acc.addPlainError(t.buf)
		}
	}
	s := t.acc.stats()
	s.Duration = end.Sub(t.start)
	if s.Duration < 0 {
		s.Duration = 0
	}
	s.TTFT = s.Duration
	if t.sse && !t.ttftAt.IsZero() {
		s.TTFT = t.ttftAt.Sub(t.start)
		if s.TTFT < 0 {
			s.TTFT = 0
		}
	}
	if s.GenPerSec == 0 && t.sse && s.TokensOut >= 2 && t.contentChunks >= 2 && !t.ttftAt.IsZero() {
		// The first token is already emitted at TTFT, so the span between the
		// first and last content chunks covers TokensOut-1 tokens. Requiring
		// at least two content chunks and minRateWindow avoids dividing by
		// microsecond gaps on single-chunk or buffered bursts.
		if genDur := t.lastContentAt.Sub(t.ttftAt); genDur >= minRateWindow {
			s.GenPerSec = float64(s.TokensOut-1) / genDur.Seconds()
		}
	}
	if s.PromptPerSec == 0 && t.sse && !t.ttftAt.IsZero() && s.TTFT >= minRateWindow {
		if uncached := s.TokensIn - s.CachedIn; uncached > 0 {
			s.PromptPerSec = float64(uncached) / s.TTFT.Seconds()
		}
	}
	t.buf, t.line = nil, nil
	done := t.done
	t.mu.Unlock()
	if done != nil {
		done(s)
	}
}

// acc accumulates facts from successive JSON payloads (SSE data lines or a
// whole body). Zero values never overwrite earlier non-zero ones, because
// e.g. anthropic's message_delta repeats usage with only output_tokens set.
type acc struct {
	in, out, cacheRead, cacheWrite, cachedOpenAI int64
	promptN, predN, cacheN                       int64
	ppsec, gpsec                                 float64
	err                                          string
	sawUsage, anthropicIn                        bool
}

type usageJSON struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheRead        int64 `json:"cache_read_input_tokens"`
	CacheCreate      int64 `json:"cache_creation_input_tokens"`
	PromptDetails    struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputDetails struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

type payload struct {
	Type    string `json:"type"`
	Choices []struct {
		Delta struct {
			Content          json.RawMessage `json:"content"`
			ReasoningContent json.RawMessage `json:"reasoning_content"`
			Reasoning        json.RawMessage `json:"reasoning"`
			ToolCalls        json.RawMessage `json:"tool_calls"`
		} `json:"delta"`
		Text json.RawMessage `json:"text"`
	} `json:"choices"`
	Usage   *usageJSON `json:"usage"`
	Timings *struct {
		PromptN    int64   `json:"prompt_n"`
		PredictedN int64   `json:"predicted_n"`
		CacheN     int64   `json:"cache_n"`
		PromptPS   float64 `json:"prompt_per_second"`
		PredPS     float64 `json:"predicted_per_second"`
	} `json:"timings"`
	Error   json.RawMessage `json:"error"`
	Message *struct {
		Usage *usageJSON `json:"usage"`
	} `json:"message"`
	Response *struct {
		Usage *usageJSON `json:"usage"`
	} `json:"response"`
	Delta json.RawMessage `json:"delta"` // anthropic block delta object, or responses text string
}

func nonEmpty(r json.RawMessage) bool {
	s := strings.TrimSpace(string(r))
	return s != "" && s != "null" && s != `""`
}

// add parses one JSON payload and reports whether it carried content (the
// first such payload defines TTFT). Malformed payloads are ignored.
func (a *acc) add(b []byte) (content bool) {
	var p payload
	if json.Unmarshal(b, &p) != nil {
		return false
	}
	return a.merge(&p)
}

func (a *acc) addBody(b []byte) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return
	}
	if b[0] != '{' {
		return
	}
	var p payload
	if json.Unmarshal(b, &p) != nil {
		return
	}
	a.merge(&p)
}

// addPlainError records a non-JSON error body as the message.
func (a *acc) addPlainError(b []byte) {
	if a.err != "" {
		return
	}
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		s = s[:500]
	}
	a.err = s
}

func (a *acc) merge(p *payload) (content bool) {
	for _, c := range p.Choices {
		if nonEmpty(c.Delta.Content) || nonEmpty(c.Delta.ReasoningContent) ||
			nonEmpty(c.Delta.Reasoning) || nonEmptyArray(c.Delta.ToolCalls) || nonEmpty(c.Text) {
			content = true
		}
	}
	switch {
	case p.Type == "content_block_delta":
		var d struct{ Text, Thinking, PartialJSON string }
		var raw map[string]json.RawMessage
		if json.Unmarshal(p.Delta, &raw) == nil {
			_ = json.Unmarshal(raw["text"], &d.Text)
			_ = json.Unmarshal(raw["thinking"], &d.Thinking)
			_ = json.Unmarshal(raw["partial_json"], &d.PartialJSON)
		}
		if d.Text != "" || d.Thinking != "" || d.PartialJSON != "" {
			content = true
		}
	case strings.HasPrefix(p.Type, "response.") && strings.HasSuffix(p.Type, ".delta"):
		var s string
		if json.Unmarshal(p.Delta, &s) == nil && s != "" {
			content = true
		}
	}
	if p.Usage != nil {
		a.usage(p.Usage)
	}
	if p.Message != nil && p.Message.Usage != nil {
		a.usage(p.Message.Usage)
	}
	if p.Response != nil && p.Response.Usage != nil {
		a.usage(p.Response.Usage)
	}
	if t := p.Timings; t != nil {
		setI(&a.promptN, t.PromptN)
		setI(&a.predN, t.PredictedN)
		setI(&a.cacheN, t.CacheN)
		setF(&a.ppsec, t.PromptPS)
		setF(&a.gpsec, t.PredPS)
	}
	if nonEmpty(p.Error) {
		var e struct {
			Message string `json:"message"`
		}
		var s string
		if json.Unmarshal(p.Error, &e) == nil && e.Message != "" {
			a.err = e.Message
		} else if json.Unmarshal(p.Error, &s) == nil && s != "" {
			a.err = s
		}
	}
	return content
}

func nonEmptyArray(r json.RawMessage) bool {
	s := strings.TrimSpace(string(r))
	return s != "" && s != "null" && s != "[]"
}

func (a *acc) usage(u *usageJSON) {
	if u.PromptTokens == 0 && u.InputTokens == 0 && u.CompletionTokens == 0 && u.OutputTokens == 0 &&
		u.CacheRead == 0 && u.CacheCreate == 0 && u.PromptDetails.Cached == 0 && u.InputDetails.Cached == 0 {
		return // ignore empty "usage": {} chunks so llama.cpp timings fallback still works
	}
	a.sawUsage = true
	setI(&a.in, u.PromptTokens)
	setI(&a.in, u.InputTokens)
	setI(&a.out, u.CompletionTokens)
	setI(&a.out, u.OutputTokens)
	setI(&a.cacheRead, u.CacheRead)
	setI(&a.cacheWrite, u.CacheCreate)
	setI(&a.cachedOpenAI, u.PromptDetails.Cached)
	setI(&a.cachedOpenAI, u.InputDetails.Cached)
	// Anthropic-style usage reports cache traffic outside input_tokens.
	if u.CacheRead > 0 || u.CacheCreate > 0 {
		a.anthropicIn = true
	}
}

func setI(dst *int64, v int64) {
	if v > 0 {
		*dst = v
	}
}

func setF(dst *float64, v float64) {
	if v > 0 {
		*dst = v
	}
}

func (a *acc) stats() Stats {
	s := Stats{TokensIn: a.in, TokensOut: a.out, Error: a.err, PromptPerSec: a.ppsec, GenPerSec: a.gpsec}
	switch {
	case a.cacheRead > 0:
		s.CachedIn = a.cacheRead
	case a.cachedOpenAI > 0:
		s.CachedIn = a.cachedOpenAI
	case a.cacheN > 0 && !a.sawUsage:
		s.CachedIn = a.cacheN
	}
	if a.anthropicIn {
		s.TokensIn += a.cacheRead + a.cacheWrite
	}
	// llama.cpp streams without include_usage still report counts in timings.
	if !a.sawUsage {
		s.TokensIn = a.promptN + a.cacheN
		s.TokensOut = a.predN
	}
	return s
}

package protocol

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// chunkReader returns 1..7 bytes per Read, cycling, and advances a fake clock
// by 1ms per Read so TTFT is deterministic.
type chunkReader struct {
	data   []byte
	sizes  []int
	i      int
	clock  *fakeClock
	closed atomic.Bool
	err    error // returned after data instead of EOF
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if c.clock != nil {
		c.clock.advance(time.Millisecond)
	}
	if len(c.data) == 0 {
		if c.err != nil {
			return 0, c.err
		}
		return 0, io.EOF
	}
	n := c.sizes[c.i%len(c.sizes)]
	c.i++
	if n > len(p) {
		n = len(p)
	}
	if n > len(c.data) {
		n = len(c.data)
	}
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}
func (c *chunkReader) Close() error { c.closed.Store(true); return nil }

type fakeClock struct{ t time.Time }

func (f *fakeClock) advance(d time.Duration) { f.t = f.t.Add(d) }
func (f *fakeClock) now() time.Time          { return f.t }

func withClock(t *testing.T) *fakeClock {
	fc := &fakeClock{t: time.Unix(1000, 0)}
	old := nowFn
	nowFn = fc.now
	t.Cleanup(func() { nowFn = old })
	return fc
}

type run struct {
	out   []byte
	stats Stats
	calls int
}

func doTap(t *testing.T, proto string, stream bool, status int, data []byte, sizes []int) run {
	t.Helper()
	fc := withClock(t)
	var r run
	cr := &chunkReader{data: data, sizes: sizes, clock: fc}
	tp := Tap(proto, stream, status, cr, fc.now(), func(s Stats) { r.stats = s; r.calls++ })
	out, err := io.ReadAll(tp)
	if err != nil {
		t.Fatal(err)
	}
	r.out = out
	if err := tp.Close(); err != nil {
		t.Fatal(err)
	}
	if !cr.closed.Load() {
		t.Fatal("underlying body not closed")
	}
	return r
}

type tapCase struct {
	file, proto string
	stream      bool
	status      int
	in, out     int64
	cached      int64
	gen, prompt float64 // 0 = not checked for exact; see derived
	derivedGen  bool
	errMsg      string
	ttftIsTotal bool
}

var tapCases = []tapCase{
	{file: "openai_chat.json", proto: OpenAI, status: 200, in: 19, out: 9, cached: 0, gen: 0, ttftIsTotal: true},
	{file: "openai_completions.json", proto: OpenAI, status: 200, in: 5, out: 8, ttftIsTotal: true},
	{file: "openai_embeddings.json", proto: OpenAI, status: 200, in: 2, out: 0, ttftIsTotal: true},
	{file: "openai_chat_stream.sse", proto: OpenAI, stream: true, status: 200, in: 19, out: 7, cached: 18, gen: 176.8033946251768, prompt: 159.6678907871627},
	{file: "openai_chat_stream_usage.sse", proto: OpenAI, stream: true, status: 200, in: 19, out: 9, cached: 18, gen: 174.6038674756646, prompt: 159.08367801463572},
	{file: "openai_stream_reasoning.sse", proto: OpenAI, stream: true, status: 200, in: 11, out: 7, derivedGen: true},
	{file: "anthropic_messages.json", proto: Anthropic, status: 200, in: 19, out: 7, cached: 18, ttftIsTotal: true},
	{file: "anthropic_messages_cache.json", proto: Anthropic, status: 200, in: 2060, out: 3, cached: 2048, ttftIsTotal: true},
	{file: "anthropic_messages_stream.sse", proto: Anthropic, stream: true, status: 200, in: 19, out: 9, cached: 18, gen: 189.41187612463304, prompt: 171.64435290078958},
	{file: "anthropic_stream_docs.sse", proto: Anthropic, stream: true, status: 200, in: 135, out: 15, cached: 100, derivedGen: true},
	{file: "anthropic_error_overloaded.sse", proto: Anthropic, stream: true, status: 200, in: 25, out: 1, errMsg: "Overloaded", ttftIsTotal: true},
	{file: "openai_error400.json", proto: OpenAI, status: 400, errMsg: "Expected 'messages' to be an array", ttftIsTotal: true},
	{file: "openai_embeddings_error400.json", proto: OpenAI, status: 400, errMsg: "Pooling type 'none' is not OAI compatible. Please use a different pooling type", ttftIsTotal: true},
	{file: "anthropic_error400.json", proto: Anthropic, status: 400, errMsg: "messages: Input should be a valid list", ttftIsTotal: true},
	// A streaming request that failed up front returns a JSON error body.
	{file: "openai_error400.json", proto: OpenAI, stream: true, status: 400, errMsg: "Expected 'messages' to be an array", ttftIsTotal: true},
}

func checkStats(t *testing.T, tc tapCase, s Stats) {
	t.Helper()
	if s.TokensIn != tc.in || s.TokensOut != tc.out || s.CachedIn != tc.cached || s.Error != tc.errMsg {
		t.Fatalf("stats = %+v, want in=%d out=%d cached=%d err=%q", s, tc.in, tc.out, tc.cached, tc.errMsg)
	}
	if tc.gen != 0 && math.Abs(s.GenPerSec-tc.gen) > 1e-9 {
		t.Fatalf("GenPerSec = %v want %v", s.GenPerSec, tc.gen)
	}
	if tc.prompt != 0 && math.Abs(s.PromptPerSec-tc.prompt) > 1e-9 {
		t.Fatalf("PromptPerSec = %v want %v", s.PromptPerSec, tc.prompt)
	}
	if tc.derivedGen {
		if s.GenPerSec > 0 {
			if s.TokensOut < 2 {
				t.Fatalf("derived GenPerSec with <2 tokens: %+v", s)
			}
		}
	}
	if tc.ttftIsTotal && s.TTFT != s.Duration {
		t.Fatalf("TTFT %v != Duration %v", s.TTFT, s.Duration)
	}
	if tc.stream && !tc.ttftIsTotal && !(s.TTFT > 0 && s.TTFT < s.Duration) {
		t.Fatalf("TTFT %v Duration %v", s.TTFT, s.Duration)
	}
	if s.Duration <= 0 {
		t.Fatalf("Duration %v", s.Duration)
	}
}

func TestTapFixtures(t *testing.T) {
	sizeSets := [][]int{{1}, {1, 2, 3, 4, 5, 6, 7}, {7, 3}, {4096}}
	for _, tc := range tapCases {
		data := fixture(t, tc.file)
		for si, sizes := range sizeSets {
			t.Run(tc.file+"/"+string(rune('a'+si)), func(t *testing.T) {
				r := doTap(t, tc.proto, tc.stream, tc.status, data, sizes)
				if !bytes.Equal(r.out, data) {
					t.Fatal("bytes were altered")
				}
				if r.calls != 1 {
					t.Fatalf("done called %d times", r.calls)
				}
				checkStats(t, tc, r.stats)
			})
		}
	}
}

// Split at every single byte offset into two Reads (the other chunking
// extreme from byte-by-byte), for every streaming fixture.
func TestTapEverySplitOffset(t *testing.T) {
	for _, tc := range tapCases {
		if !tc.stream || tc.status >= 400 {
			continue
		}
		data := fixture(t, tc.file)
		for off := 1; off < len(data); off++ {
			fc := withClock(t)
			var s Stats
			var calls int
			cr := &splitReader{parts: [][]byte{data[:off], data[off:]}}
			tp := Tap(tc.proto, true, 200, cr, fc.now(), func(x Stats) { s = x; calls++ })
			out, _ := io.ReadAll(tp)
			if !bytes.Equal(out, data) || calls != 1 {
				t.Fatalf("%s off %d: calls=%d", tc.file, off, calls)
			}
			if s.TokensIn != tc.in || s.TokensOut != tc.out || s.Error != tc.errMsg {
				t.Fatalf("%s off %d: %+v", tc.file, off, s)
			}
		}
	}
}

type splitReader struct{ parts [][]byte }

func (s *splitReader) Read(p []byte) (int, error) {
	if len(s.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.parts[0])
	s.parts[0] = s.parts[0][n:]
	if len(s.parts[0]) == 0 {
		s.parts = s.parts[1:]
	}
	return n, nil
}
func (s *splitReader) Close() error { return nil }

func TestTapTTFTAndTimings(t *testing.T) {
	// Each Read advances the clock 1ms. In the reasoning fixture the first
	// content chunk (reasoning_content) must set TTFT, not the empty-content
	// role chunk before it, and TTFT must not move when later chunks arrive.
	data := fixture(t, "openai_stream_reasoning.sse")
	r := doTap(t, OpenAI, true, 200, data, []int{len(data)})
	// One big read: first line and everything share a single timestamp.
	if r.stats.TTFT != time.Millisecond || r.stats.Duration <= r.stats.TTFT {
		t.Fatalf("%+v", r.stats)
	}

	// Feed lines in separate reads and check TTFT lands on the read that
	// completes the first content line.
	lines := strings.SplitAfter(string(data), "\n\n")
	fc := withClock(t)
	var s Stats
	cr := &splitReader{}
	for _, l := range lines {
		if l != "" {
			cr.parts = append(cr.parts, []byte(l))
		}
	}
	tp := Tap(OpenAI, true, 200, &advReader{splitReader: cr, fc: fc}, fc.now(), func(x Stats) { s = x })
	_, _ = io.ReadAll(tp)
	// Reads: role chunk (1ms), reasoning chunk (2ms) -> TTFT.
	if s.TTFT != 2*time.Millisecond {
		t.Fatalf("TTFT %v", s.TTFT)
	}
	if s.Duration <= s.TTFT {
		t.Fatalf("Duration %v", s.Duration)
	}
}

func TestTapDerivedRatesAndBurstGuards(t *testing.T) {
	// Normal multi-chunk stream with realistic timing:
	// role chunk at 50ms, first content at 100ms (TTFT=100ms), last content at 200ms (genDur=100ms), usage+DONE at 205ms.
	// TokensIn=150, CachedIn=100 (uncached=50 -> PP = 50 / 0.1 = 500 tok/s).
	// TokensOut=11 (11-1=10 tokens over 0.1s -> TG = 100 tok/s).
	parts := []struct {
		wait time.Duration
		body string
	}{
		{50 * time.Millisecond, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"},
		{50 * time.Millisecond, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"},
		{100 * time.Millisecond, "data: {\"choices\":[{\"delta\":{\"content\":\"b\"}}]}\n\n"},
		{5 * time.Millisecond, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":150,\"completion_tokens\":11,\"prompt_tokens_details\":{\"cached_tokens\":100}}}\n\ndata: [DONE]\n\n"},
	}
	runTimed := func(steps []struct {
		wait time.Duration
		body string
	}) Stats {
		fc := withClock(t)
		var s Stats
		pr := &timedReader{steps: steps, fc: fc}
		tp := Tap(OpenAI, true, 200, pr, fc.now(), func(x Stats) { s = x })
		_, _ = io.ReadAll(tp)
		_ = tp.Close()
		return s
	}
	s := runTimed(parts)
	if s.TTFT != 100*time.Millisecond {
		t.Fatalf("TTFT = %v, want 100ms", s.TTFT)
	}
	if math.Abs(s.GenPerSec-100) > 1e-9 {
		t.Fatalf("GenPerSec = %v, want 100", s.GenPerSec)
	}
	if math.Abs(s.PromptPerSec-500) > 1e-9 {
		t.Fatalf("PromptPerSec = %v, want 500", s.PromptPerSec)
	}

	// Single-chunk burst (e.g. 4 speculative tokens in 1 chunk, then usage+DONE 10us later):
	// must NOT explode to 400,000 tok/s.
	burst := runTimed([]struct {
		wait time.Duration
		body string
	}{
		{100 * time.Millisecond, "data: {\"choices\":[{\"delta\":{\"content\":\"hello world\"}}]}\n\n"},
		{10 * time.Microsecond, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n"},
	})
	if burst.GenPerSec != 0 {
		t.Fatalf("single-chunk burst GenPerSec = %v, want 0", burst.GenPerSec)
	}

	// Single output token across chunks: decode rate is undefined (TokensOut < 2).
	oneTok := runTimed([]struct {
		wait time.Duration
		body string
	}{
		{100 * time.Millisecond, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"},
		{50 * time.Millisecond, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"},
	})
	if oneTok.GenPerSec != 0 {
		t.Fatalf("1-token GenPerSec = %v, want 0", oneTok.GenPerSec)
	}

	// Sub-10ms TCP burst with 2 content chunks: must NOT produce bogus huge TPS.
	fastBurst := runTimed([]struct {
		wait time.Duration
		body string
	}{
		{100 * time.Millisecond, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"},
		{500 * time.Microsecond, "data: {\"choices\":[{\"delta\":{\"content\":\"b\"}}]}\n\n"},
		{100 * time.Microsecond, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n"},
	})
	if fastBurst.GenPerSec != 0 {
		t.Fatalf("sub-10ms burst GenPerSec = %v, want 0", fastBurst.GenPerSec)
	}
}

type timedReader struct {
	steps []struct {
		wait time.Duration
		body string
	}
	fc *fakeClock
}

func (r *timedReader) Read(p []byte) (int, error) {
	if len(r.steps) == 0 {
		return 0, io.EOF
	}
	st := r.steps[0]
	r.steps = r.steps[1:]
	r.fc.advance(st.wait)
	return copy(p, st.body), nil
}
func (r *timedReader) Close() error { return nil }

type advReader struct {
	*splitReader
	fc *fakeClock
}

func (a *advReader) Read(p []byte) (int, error) {
	a.fc.advance(time.Millisecond)
	return a.splitReader.Read(p)
}

func TestTapNeverDelaysBytes(t *testing.T) {
	// A partial line must be returned immediately even though the tap has
	// not seen the newline.
	pr, pw := io.Pipe()
	var calls int
	tp := Tap(OpenAI, true, 200, pr, time.Now(), func(Stats) { calls++ })
	go func() { _, _ = pw.Write([]byte(`data: {"choices":[{"delta":{"con`)) }()
	buf := make([]byte, 100)
	n, err := tp.Read(buf)
	if err != nil || string(buf[:n]) != `data: {"choices":[{"delta":{"con` {
		t.Fatalf("%q %v", buf[:n], err)
	}
	if calls != 0 {
		t.Fatal("done too early")
	}
	_ = tp.Close()
	if calls != 1 {
		t.Fatalf("calls %d", calls)
	}
}

func TestTapEarlyClose(t *testing.T) {
	data := fixture(t, "openai_chat_stream_usage.sse")
	fc := withClock(t)
	var s Stats
	var calls int
	cr := &chunkReader{data: data, sizes: []int{200}, clock: fc}
	tp := Tap(OpenAI, true, 200, cr, fc.now(), func(x Stats) { s = x; calls++ })
	buf := make([]byte, 200)
	for i := 0; i < 3; i++ {
		if _, err := tp.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 0 {
		t.Fatal("early")
	}
	if err := tp.Close(); err != nil || calls != 1 || !cr.closed.Load() {
		t.Fatalf("close: %v calls=%d", err, calls)
	}
	// No usage seen yet; partial stats are fine but must be coherent.
	if s.TokensOut != 0 || s.Duration != 3*time.Millisecond || s.TTFT > s.Duration {
		t.Fatalf("%+v", s)
	}
	_ = tp.Close()
	_, _ = tp.Read(buf)
	if calls != 1 {
		t.Fatalf("done called %d times", calls)
	}
}

func TestTapReadError(t *testing.T) {
	boom := errors.New("boom")
	fc := withClock(t)
	var calls int
	cr := &chunkReader{data: []byte("data: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n"), sizes: []int{5}, err: boom, clock: fc}
	var s Stats
	tp := Tap(OpenAI, true, 200, cr, fc.now(), func(x Stats) { s = x; calls++ })
	_, err := io.ReadAll(tp)
	if !errors.Is(err, boom) || calls != 1 || s.TokensIn != 4 || s.TokensOut != 2 {
		t.Fatalf("%v %d %+v", err, calls, s)
	}
	_ = tp.Close()
	if calls != 1 {
		t.Fatal("double done")
	}
}

func TestTapNoTrailingNewlineAndCRLF(t *testing.T) {
	data := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\r\n\r\ndata: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2}}")
	r := doTap(t, OpenAI, true, 200, data, []int{3})
	if r.stats.TokensIn != 1 || r.stats.TokensOut != 2 || r.stats.TTFT == 0 {
		t.Fatalf("%+v", r.stats)
	}
}

func TestTapMalformed(t *testing.T) {
	data := []byte(strings.Join([]string{
		": keep-alive comment",
		"data: {not json",
		"data:",
		"data: [DONE]",
		"data: 12",
		"event: whatever",
		`data: {"choices":"wrong type","usage":{"prompt_tokens":"x"}}`,
		`data: {"choices":[{"delta":{"content":"hi"}}]}`,
		"data: " + strings.Repeat("z", 10),
		`data: {"usage":{"prompt_tokens":3,"completion_tokens":4}}`,
		"",
	}, "\n"))
	r := doTap(t, OpenAI, true, 200, data, []int{1})
	if !bytes.Equal(r.out, data) || r.stats.TokensIn != 3 || r.stats.TokensOut != 4 || r.stats.TTFT == 0 {
		t.Fatalf("%+v", r.stats)
	}
	// Garbage non-stream bodies.
	for _, b := range []string{"", "not json", "{", "[1,2]", `{"usage":"x"}`, "null"} {
		r := doTap(t, OpenAI, false, 200, []byte(b), []int{2})
		if r.calls != 1 || r.stats.TokensIn != 0 || r.stats.Error != "" {
			t.Fatalf("%q: %+v", b, r.stats)
		}
	}
}

func TestTapPlainTextError(t *testing.T) {
	r := doTap(t, OpenAI, false, 502, []byte("upstream exploded\n"), []int{4})
	if r.stats.Error != "upstream exploded" {
		t.Fatalf("%+v", r.stats)
	}
	r = doTap(t, OpenAI, false, 500, []byte(`{"error":"plain string"}`), []int{4})
	if r.stats.Error != "plain string" {
		t.Fatalf("%+v", r.stats)
	}
}

func TestTapOversizedBody(t *testing.T) {
	big := append([]byte(`{"usage":{"prompt_tokens":9,"completion_tokens":9},"pad":"`), bytes.Repeat([]byte("a"), maxBodyParse+10)...)
	big = append(big, `"}`...)
	r := doTap(t, OpenAI, false, 200, big, []int{1 << 16})
	if !bytes.Equal(r.out, big) || r.calls != 1 {
		t.Fatal("pass-through broken")
	}
	if r.stats.TokensIn != 0 || r.stats.Duration <= 0 {
		t.Fatalf("oversized body should be unparsed: %+v", r.stats)
	}
	// Just under the limit still parses.
	ok := append([]byte(`{"usage":{"prompt_tokens":9,"completion_tokens":8},"pad":"`), bytes.Repeat([]byte("a"), maxBodyParse-100)...)
	ok = append(ok, `"}`...)
	r = doTap(t, OpenAI, false, 200, ok, []int{1 << 16})
	if r.stats.TokensIn != 9 || r.stats.TokensOut != 8 {
		t.Fatalf("%+v", r.stats)
	}
}

func TestTapOversizedSSELine(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("data: {\"pad\":\"")
	b.Write(bytes.Repeat([]byte("a"), maxSSELine+5))
	b.WriteString("\"}\n\n")
	b.WriteString(`data: {"usage":{"prompt_tokens":2,"completion_tokens":3}}` + "\n\n")
	r := doTap(t, OpenAI, true, 200, b.Bytes(), []int{1 << 15})
	if !bytes.Equal(r.out, b.Bytes()) || r.stats.TokensIn != 2 || r.stats.TokensOut != 3 {
		t.Fatalf("%+v", r.stats)
	}
}

func TestTapNilBodyAndNilDone(t *testing.T) {
	var calls int
	tp := Tap(OpenAI, false, 200, nil, time.Now(), func(Stats) { calls++ })
	if n, err := tp.Read(make([]byte, 4)); n != 0 || err != io.EOF || calls != 1 {
		t.Fatalf("%d %v %d", n, err, calls)
	}
	tp = Tap(OpenAI, true, 200, io.NopCloser(strings.NewReader("data: {}\n")), time.Now(), nil)
	_, _ = io.ReadAll(tp)
	_ = tp.Close()
}

func TestTapConcurrentCloseDuringRead(t *testing.T) {
	pr, pw := io.Pipe()
	var calls atomic.Int32
	tp := Tap(OpenAI, true, 200, pr, time.Now(), func(Stats) { calls.Add(1) })
	go func() {
		for i := 0; i < 50; i++ {
			if _, err := pw.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")); err != nil {
				return
			}
		}
	}()
	readDone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, tp); close(readDone) }()
	time.Sleep(5 * time.Millisecond)
	_ = tp.Close()
	_ = pw.Close()
	<-readDone
	if calls.Load() != 1 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestTapResponsesAPI(t *testing.T) {
	data := []byte(`event: response.created
data: {"type":"response.created","response":{"id":"r"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"Hi"}

event: response.completed
data: {"type":"response.completed","response":{"usage":{"input_tokens":8,"output_tokens":2,"input_tokens_details":{"cached_tokens":4}}}}

`)
	r := doTap(t, OpenAI, true, 200, data, []int{5})
	s := r.stats
	if s.TokensIn != 8 || s.TokensOut != 2 || s.CachedIn != 4 || s.TTFT <= 0 || s.TTFT >= s.Duration {
		t.Fatalf("%+v", s)
	}
}

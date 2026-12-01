package protocol

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func FuzzInspect(f *testing.F) {
	f.Add("/v1/chat/completions", `{"model":"m","stream":true}`)
	f.Add("/v1/chat/completions", `{"model":"m","stream":true,"stream_options":{"include_usage":false}}`)
	f.Add("/v1/completions", `{"model":"m","stream":true,"stream_options":null}`)
	f.Add("/anthropic/v1/messages", `{"model":"m","max_tokens":1}`)
	f.Add("/anthropic/v1", `{"model":1}`)
	f.Add("/v1/embeddings", ` {} `)
	f.Add("/x", `[`)
	f.Fuzz(func(t *testing.T, path, body string) {
		r, err := Inspect(path, []byte(body))
		if err != nil {
			return
		}
		if r.Model == "" {
			t.Fatal("accepted a request without a model")
		}
		if r.Protocol != OpenAI && r.Protocol != Anthropic {
			t.Fatalf("protocol %q", r.Protocol)
		}
		if !strings.HasPrefix(r.Path, "/v1") {
			t.Fatalf("upstream path %q", r.Path)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(r.Body, &m); err != nil {
			t.Fatalf("rewritten body is not a JSON object: %q", r.Body)
		}
		if !bytes.Equal(r.Body, []byte(body)) {
			// Only streaming OpenAI completions may be rewritten, and then
			// usage must be requested.
			if !r.Stream || r.Protocol != OpenAI || !bytes.Contains(r.Body, []byte("include_usage")) {
				t.Fatalf("body rewritten unexpectedly: %q -> %q", body, r.Body)
			}
		}
		// encoding/json matches keys case-insensitively ("MODEL" routes), so
		// only compare when the exact key is present.
		if raw, ok := m["model"]; ok {
			var model string
			if err := json.Unmarshal(raw, &model); err == nil && model != r.Model && !bytes.Contains(bytes.ToLower([]byte(body)), []byte(`"model"`)) {
				t.Fatalf("model changed by the rewrite: %q vs %q", raw, r.Model)
			}
		}
	})
}

// FuzzTap feeds arbitrary upstream bodies through the metering tap: bytes
// must pass through untouched, in any read size, and done must fire once.
func FuzzTap(f *testing.F) {
	f.Add("openai", true, 200, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	f.Add("anthropic", true, 200, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n")
	f.Add("openai", false, 200, `{"usage":{"prompt_tokens":1,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}`)
	f.Add("anthropic", false, 500, `{"error":{"message":"x"}}`)
	f.Add("openai", false, 502, "<html>bad gateway</html>")
	f.Add("openai", true, 200, "data: \xff\xfe\n\n\r\n:\n")
	f.Fuzz(func(t *testing.T, proto string, stream bool, status int, body string) {
		for _, reader := range []io.Reader{strings.NewReader(body), iotest.OneByteReader(strings.NewReader(body)), iotest.HalfReader(strings.NewReader(body))} {
			calls := 0
			var st Stats
			tp := Tap(proto, stream, status, io.NopCloser(reader), time.Now(), func(s Stats) { calls++; st = s })
			got, err := io.ReadAll(tp)
			if err != nil || string(got) != body {
				t.Fatalf("tap altered the stream: %q vs %q (%v)", got, body, err)
			}
			tp.Close()
			tp.Close()
			if calls != 1 {
				t.Fatalf("done called %d times", calls)
			}
			if st.TokensIn < 0 || st.TokensOut < 0 || st.CachedIn < 0 || st.Duration < 0 {
				t.Fatalf("negative stats: %+v", st)
			}
		}
	})
}

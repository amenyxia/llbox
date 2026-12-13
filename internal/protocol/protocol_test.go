package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInspect(t *testing.T) {
	tests := []struct {
		name, path, body string
		proto, upPath    string
		model            string
		stream           bool
		wantBody         string // "" = identical to input
		errStatus        int
	}{
		{name: "chat", path: "/v1/chat/completions", body: `{"model":"m","messages":[]}`, proto: OpenAI, upPath: "/v1/chat/completions", model: "m"},
		{name: "chat stream adds usage", path: "/v1/chat/completions", body: `{"model":"m","stream":true}`, proto: OpenAI, upPath: "/v1/chat/completions", model: "m", stream: true,
			wantBody: `{"model":"m","stream":true,"stream_options":{"include_usage":true}}`},
		{name: "completions stream adds usage keeps formatting", path: "/v1/completions", body: "{\n \"model\": \"m\",\n \"stream\": true\n}\n", proto: OpenAI, upPath: "/v1/completions", model: "m", stream: true,
			wantBody: "{\n \"model\": \"m\",\n \"stream\": true\n,\"stream_options\":{\"include_usage\":true}}"},
		{name: "stream_options null", path: "/v1/chat/completions", body: `{"model":"m","stream":true,"stream_options":null}`, proto: OpenAI, upPath: "/v1/chat/completions", model: "m", stream: true,
			wantBody: `{"model":"m","stream":true,"stream_options":{"include_usage":true}}`},
		{name: "tokenize rewrite", path: "/v1/tokenize", body: `{"model":"m","content":"hi"}`, proto: OpenAI, upPath: "/tokenize", model: "m"},
		{name: "detokenize rewrite", path: "/v1/detokenize", body: `{"model":"m","tokens":[1,2]}`, proto: OpenAI, upPath: "/detokenize", model: "m"},
		{name: "include_usage false respected", path: "/v1/chat/completions", body: `{"model":"m","stream":true,"stream_options":{"include_usage":false}}`, proto: OpenAI, upPath: "/v1/chat/completions", model: "m", stream: true},
		{name: "include_usage true kept", path: "/v1/chat/completions", body: `{"model":"m","stream":true, "stream_options":{"include_usage":true}}`, proto: OpenAI, upPath: "/v1/chat/completions", model: "m", stream: true},
		{name: "stream_options without include_usage", path: "/v1/chat/completions", body: `{"model":"m","stream":true,"stream_options":{"x":1}}`, proto: OpenAI, upPath: "/v1/chat/completions", model: "m", stream: true,
			wantBody: `{"model":"m","stream":true,"stream_options":{"include_usage":true,"x":1}}`},
		{name: "embeddings stream flag untouched", path: "/v1/embeddings", body: `{"model":"m","stream":true}`, proto: OpenAI, upPath: "/v1/embeddings", model: "m", stream: true},
		{name: "responses", path: "/v1/responses", body: `{"model":"m","input":"x"}`, proto: OpenAI, upPath: "/v1/responses", model: "m"},
		{name: "rerank", path: "/v1/rerank", body: `{"model":"m"}`, proto: OpenAI, upPath: "/v1/rerank", model: "m"},
		{name: "anthropic", path: "/anthropic/v1/messages", body: `{"model":"m","stream":true,"max_tokens":1}`, proto: Anthropic, upPath: "/v1/messages", model: "m", stream: true},
		{name: "anthropic count_tokens", path: "/anthropic/v1/messages/count_tokens", body: `{"model":"m"}`, proto: Anthropic, upPath: "/v1/messages/count_tokens", model: "m"},
		{name: "whitespace body", path: "/v1/chat/completions", body: "  \n{\"model\":\"m\"}\n", proto: OpenAI, upPath: "/v1/chat/completions", model: "m"},
		{name: "empty body", path: "/v1/chat/completions", body: ``, errStatus: 400},
		{name: "bad json", path: "/v1/chat/completions", body: `{"model":`, errStatus: 400},
		{name: "array body", path: "/v1/chat/completions", body: `[]`, errStatus: 400},
		{name: "missing model", path: "/v1/chat/completions", body: `{}`, errStatus: 400},
		{name: "null model", path: "/v1/chat/completions", body: `{"model":null}`, errStatus: 400},
		{name: "numeric model", path: "/v1/chat/completions", body: `{"model":3}`, errStatus: 400},
		{name: "stream not bool", path: "/v1/chat/completions", body: `{"model":"m","stream":"yes"}`, errStatus: 400},
		{name: "bad stream_options", path: "/v1/chat/completions", body: `{"model":"m","stream":true,"stream_options":5}`, errStatus: 400},
		{name: "unknown path", path: "/foo", body: `{"model":"m"}`, errStatus: 404},
		{name: "anthropic missing model", path: "/anthropic/v1/messages", body: `{}`, errStatus: 400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Inspect(tc.path, []byte(tc.body))
			if tc.errStatus != 0 {
				var pe *Error
				if !errors.As(err, &pe) || pe.Status != tc.errStatus || pe.Message == "" || pe.Type == "" || pe.Error() == "" {
					t.Fatalf("want *Error %d, got %v", tc.errStatus, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.Protocol != tc.proto || r.Path != tc.upPath || r.Model != tc.model || r.Stream != tc.stream {
				t.Fatalf("route = %+v", r)
			}
			want := tc.wantBody
			if want == "" {
				want = tc.body
			}
			got := string(r.Body)
			if tc.wantBody == "" && strings.TrimSpace(tc.body) != tc.body {
				want = tc.body // unchanged bodies keep the original bytes, whitespace included
			}
			if got != want {
				t.Fatalf("body\n got %s\nwant %s", got, want)
			}
			if tc.wantBody != "" {
				var m map[string]any
				if err := json.Unmarshal(r.Body, &m); err != nil {
					t.Fatalf("rewritten body invalid: %v", err)
				}
				so, _ := m["stream_options"].(map[string]any)
				if so["include_usage"] != true {
					t.Fatalf("include_usage not set: %s", r.Body)
				}
			}
		})
	}
}

func TestInspectEmptyObjectSplice(t *testing.T) {
	// "model" is required, so exercise the splice helper directly.
	out, err := addIncludeUsage([]byte(`{}`), nil)
	if err != nil || string(out) != `{"stream_options":{"include_usage":true}}` {
		t.Fatalf("%s %v", out, err)
	}
}

func TestInspectRequestMultipart(t *testing.T) {
	buildBody := func(fields map[string]string, fileField, fileName string, fileData []byte) (string, []byte) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		if fileField != "" {
			fw, err := mw.CreateFormFile(fileField, fileName)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fw.Write(fileData); err != nil {
				t.Fatal(err)
			}
		}
		for k, v := range fields {
			if err := mw.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		return mw.FormDataContentType(), buf.Bytes()
	}

	audio := []byte{0x00, 0x01, 0xfe, 0xff, '\r', '\n', 'w', 'a', 'v'}
	ct, body := buildBody(map[string]string{"model": "whisper-1", "stream": "true"}, "file", "a.wav", audio)
	r, err := InspectRequest("/v1/audio/transcriptions", ct, body)
	if err != nil {
		t.Fatal(err)
	}
	if r.Protocol != OpenAI || r.Path != "/v1/audio/transcriptions" || r.Model != "whisper-1" || !r.Stream {
		t.Fatalf("unexpected route: %+v", r)
	}
	if !bytes.Equal(r.Body, body) {
		t.Fatal("multipart body was modified")
	}

	ctNoStream, bodyNoStream := buildBody(map[string]string{"model": "whisper-1"}, "file", "a.wav", audio)
	r, err = InspectRequest("/v1/images/edits", ctNoStream, bodyNoStream)
	if err != nil || r.Model != "whisper-1" || r.Stream || !bytes.Equal(r.Body, bodyNoStream) {
		t.Fatalf("images/edits: r=%+v err=%v", r, err)
	}

	for _, tc := range []struct {
		name, path, ct string
		body           []byte
	}{
		{"missing model", "/v1/audio/transcriptions", func() string { c, _ := buildBody(nil, "file", "a.wav", audio); return c }(), func() []byte { _, b := buildBody(nil, "file", "a.wav", audio); return b }()},
		{"empty model", "/v1/audio/transcriptions", func() string { c, _ := buildBody(map[string]string{"model": "  "}, "", "", nil); return c }(), func() []byte { _, b := buildBody(map[string]string{"model": "  "}, "", "", nil); return b }()},
		{"bad stream", "/v1/audio/transcriptions", func() string {
			c, _ := buildBody(map[string]string{"model": "m", "stream": "yes"}, "", "", nil)
			return c
		}(), func() []byte {
			_, b := buildBody(map[string]string{"model": "m", "stream": "yes"}, "", "", nil)
			return b
		}()},
		{"missing boundary", "/v1/audio/transcriptions", "multipart/form-data", body},
		{"anthropic multipart rejected", "/anthropic/v1/messages", ct, body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := InspectRequest(tc.path, tc.ct, tc.body)
			var pe *Error
			if !errors.As(err, &pe) || pe.Status != 400 || pe.Type != "invalid_request_error" {
				t.Fatalf("want 400 *Error, got %v", err)
			}
		})
	}
}

func TestSetModelForMultipart(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "clip.wav")
	if err != nil {
		t.Fatal(err)
	}
	audio := []byte{0x00, 0x02, 0xff, '\r', '\n', 'd', 'a', 't', 'a'}
	fw.Write(audio)
	mw.WriteField("model", "node1:whisper")
	mw.WriteField("language", "en")
	mw.Close()

	ct := mw.FormDataContentType()
	out, ok := SetModelFor(ct, buf.Bytes(), "whisper")
	if !ok {
		t.Fatal("SetModelFor failed")
	}
	r, err := InspectRequest("/v1/audio/transcriptions", ct, out)
	if err != nil || r.Model != "whisper" {
		t.Fatalf("rewritten inspect: r=%+v err=%v", r, err)
	}
	// Verify file bytes and language field were preserved intact.
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", bytes.NewReader(out))
	req.Header.Set("Content-Type", ct)
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	if req.FormValue("model") != "whisper" || req.FormValue("language") != "en" {
		t.Fatalf("fields: model=%q language=%q", req.FormValue("model"), req.FormValue("language"))
	}
	f, _, err := req.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gotAudio, _ := io.ReadAll(f)
	if !bytes.Equal(gotAudio, audio) {
		t.Fatalf("audio modified: got %x want %x", gotAudio, audio)
	}
}

func TestWriteError(t *testing.T) {
	tests := []struct {
		proto      string
		status     int
		typ        string
		retry      time.Duration
		wantRetry  string
		wantType   string
		wantOpenAI string
	}{
		{OpenAI, 429, "rate_limit_error", 1500 * time.Millisecond, "2", "rate_limit_error", "rate_limit_exceeded"},
		{OpenAI, 429, "rate_limit_error", 0, "", "rate_limit_error", "rate_limit_exceeded"},
		{OpenAI, 401, "authentication_error", 5 * time.Second, "", "authentication_error", "invalid_api_key"},
		{OpenAI, 404, "", 0, "", "not_found_error", ""},
		{Anthropic, 429, "rate_limit_error", 30 * time.Second, "30", "rate_limit_error", ""},
		{Anthropic, 529, "overloaded_error", 0, "", "overloaded_error", ""},
		{Anthropic, 500, "", 0, "", "api_error", ""},
		{"", 403, "permission_error", 0, "", "permission_error", ""},
	}
	for _, tc := range tests {
		rec := httptest.NewRecorder()
		WriteError(rec, tc.proto, tc.status, tc.typ, "boom \"quoted\"", tc.retry)
		if rec.Code != tc.status {
			t.Fatalf("status %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("content-type %q", ct)
		}
		if got := rec.Header().Get("Retry-After"); got != tc.wantRetry {
			t.Fatalf("%+v Retry-After %q", tc, got)
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if tc.proto == Anthropic {
			e := m["error"].(map[string]any)
			if m["type"] != "error" || e["type"] != tc.wantType || e["message"] != "boom \"quoted\"" {
				t.Fatalf("%v", m)
			}
			continue
		}
		e := m["error"].(map[string]any)
		if e["type"] != tc.wantType || e["message"] != "boom \"quoted\"" {
			t.Fatalf("%v", m)
		}
		if tc.wantOpenAI == "" && e["code"] != nil || tc.wantOpenAI != "" && e["code"] != tc.wantOpenAI {
			t.Fatalf("code %v", e["code"])
		}
	}
	_ = http.StatusOK
}

func TestListModels(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ms := []ModelInfo{{ID: "a", OwnedBy: "me", Created: ts}, {ID: "b"}}

	var o struct {
		Object string `json:"object"`
		Data   []struct {
			ID, Object, OwnedBy string `json:"-"`
		} `json:"data"`
	}
	_ = o
	var got map[string]any
	if err := json.Unmarshal(ListModels(OpenAI, ms), &got); err != nil {
		t.Fatal(err)
	}
	d := got["data"].([]any)
	a := d[0].(map[string]any)
	if got["object"] != "list" || len(d) != 2 || a["id"] != "a" || a["object"] != "model" ||
		a["owned_by"] != "me" || a["created"] != float64(ts.Unix()) {
		t.Fatalf("%v", got)
	}
	if b := d[1].(map[string]any); b["owned_by"] != "llbox" || b["created"] != float64(0) {
		t.Fatalf("%v", b)
	}

	got = nil
	if err := json.Unmarshal(ListModels(Anthropic, ms), &got); err != nil {
		t.Fatal(err)
	}
	d = got["data"].([]any)
	a = d[0].(map[string]any)
	if got["has_more"] != false || got["first_id"] != "a" || got["last_id"] != "b" ||
		a["type"] != "model" || a["display_name"] != "a" || a["created_at"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("%v", got)
	}

	for _, p := range []string{OpenAI, Anthropic} {
		s := string(ListModels(p, nil))
		if !strings.Contains(s, `"data":[]`) {
			t.Fatalf("%s: %s", p, s)
		}
	}
	if s := string(ListModels(Anthropic, nil)); !strings.Contains(s, `"first_id":null`) {
		t.Fatal(s)
	}
}

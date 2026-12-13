package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMCPBridge(t *testing.T) {
	var mu sync.Mutex
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		var m map[string]any
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &m)
		if m["id"] == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if m["method"] == "boom" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"code":"unauthenticated","message":"bad key"}}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"echo": m["method"]}})
	}))
	defer srv.Close()

	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","method":"notifications/initialized"}

{"jsonrpc":"2.0","id":"x","method":"boom"}
{"jsonrpc":"2.0","id":3,"method":"tools/list"}
`)
	var out, errOut bytes.Buffer
	t.Setenv("LLBOX_API_KEY", "llb_k_s")
	if code := runMCPBridge([]string{"--url", srv.URL, "--data-dir", t.TempDir()}, in, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 responses, got %q", out.String())
	}
	byID := map[string]string{}
	for _, line := range lines {
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid json %q: %v", line, err)
		}
		byID[string(m.ID)] = line
	}
	if !strings.Contains(byID["1"], `"echo":"initialize"`) || !strings.Contains(byID["3"], `"echo":"tools/list"`) {
		t.Fatalf("responses: %v", byID)
	}
	if !strings.Contains(byID[`"x"`], "refused the API key") {
		t.Fatalf("error response: %s", byID[`"x"`])
	}
	for _, a := range gotAuth {
		if a != "Bearer llb_k_s" {
			t.Fatalf("auth header %q", a)
		}
	}

	// LLBOX_URL env fallback.
	out.Reset()
	errOut.Reset()
	t.Setenv("LLBOX_URL", srv.URL)
	if code := runMCPBridge([]string{"--data-dir", t.TempDir()}, strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`+"\n"), &out, &errOut); code != 0 {
		t.Fatalf("LLBOX_URL exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"echo":"ping"`) {
		t.Fatalf("LLBOX_URL response: %s", out.String())
	}

	// Invalid URL rejected at startup.
	if code := runMCPBridge([]string{"--url", "not-a-url"}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Fatalf("invalid url exit %d", code)
	}

	// No key: refuses to start.
	t.Setenv("LLBOX_API_KEY", "")
	if code := runMCPBridge([]string{"--url", srv.URL}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Fatalf("no key exit %d", code)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestMCPBridgeConcurrent(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &m)
		if m["method"] == "slow" {
			close(slowStarted)
			<-releaseSlow
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"method": m["method"]}})
	}))
	defer srv.Close()

	pr, pw := io.Pipe()
	var out, errOut syncBuffer
	t.Setenv("LLBOX_API_KEY", "llb_k_s")
	done := make(chan int, 1)
	go func() {
		done <- runMCPBridge([]string{"--url", srv.URL, "--data-dir", t.TempDir()}, pr, &out, &errOut)
	}()

	io.WriteString(pw, `{"jsonrpc":"2.0","id":1,"method":"slow"}`+"\n")
	<-slowStarted
	io.WriteString(pw, `{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")

	// Wait for fast ping response to arrive while slow is still blocked.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if strings.Contains(out.String(), `"method":"ping"`) {
			break
		}
		if time.Now().After(deadline) {
			close(releaseSlow)
			pw.Close()
			t.Fatalf("fast request was blocked by slow request; out=%q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(releaseSlow)
	pw.Close()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"method":"slow"`) {
		t.Fatalf("missing slow response: %q", out.String())
	}
}

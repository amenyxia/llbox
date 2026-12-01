package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPBridge(t *testing.T) {
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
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
	if !strings.Contains(lines[0], `"echo":"initialize"`) || !strings.Contains(lines[2], `"id":3`) {
		t.Fatalf("responses: %q", lines)
	}
	if !strings.Contains(lines[1], `"id":"x"`) || !strings.Contains(lines[1], "refused the API key") {
		t.Fatalf("error response: %s", lines[1])
	}
	for _, a := range gotAuth {
		if a != "Bearer llb_k_s" {
			t.Fatalf("auth header %q", a)
		}
	}

	// No key: refuses to start.
	t.Setenv("LLBOX_API_KEY", "")
	if code := runMCPBridge([]string{"--url", srv.URL}, strings.NewReader(""), &out, &errOut); code != 2 {
		t.Fatalf("no key exit %d", code)
	}
}

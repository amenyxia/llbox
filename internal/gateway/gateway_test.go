package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func do(t *testing.T, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHealth(t *testing.T) {
	rec := do(t, "GET", "/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var body map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body["ok"] {
		t.Errorf("body %q err %v", rec.Body, err)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content-type %q", ct)
	}
}

func TestNoRoute(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"GET", "/"},
		{"GET", "/v1/models"},
		{"POST", "/v1/chat/completions"},
		{"GET", "/anthropic/v1/messages"},
		{"DELETE", "/whatever"},
		{"POST", "/health"}, // health is GET-only; falls through to no_route
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := do(t, tc.method, tc.path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status %d", rec.Code)
			}
			var body struct {
				Error struct{ Code, Message string }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Error.Code != "no_route" || body.Error.Message == "" {
				t.Errorf("body %+v", body)
			}
		})
	}
}

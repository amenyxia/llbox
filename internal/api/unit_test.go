package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOptionalTimeDistinguishesAbsentNullAndValue(t *testing.T) {
	var in keyInput
	if err := json.Unmarshal([]byte(`{}`), &in); err != nil || in.ExpiresAt.Set {
		t.Errorf("absent: %+v %v", in.ExpiresAt, err)
	}
	in = keyInput{}
	if err := json.Unmarshal([]byte(`{"expires_at":null}`), &in); err != nil || !in.ExpiresAt.Set || in.ExpiresAt.Value != nil {
		t.Errorf("null: %+v %v", in.ExpiresAt, err)
	}
	in = keyInput{}
	if err := json.Unmarshal([]byte(`{"expires_at":"2030-01-02T03:04:05Z"}`), &in); err != nil ||
		!in.ExpiresAt.Set || in.ExpiresAt.Value == nil || !in.ExpiresAt.Value.Equal(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("value: %+v %v", in.ExpiresAt, err)
	}
	for _, bad := range []string{`{"expires_at":"soon"}`, `{"expires_at":12}`, `{"expires_at":""}`} {
		if err := json.Unmarshal([]byte(bad), &in); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestBearerParsing(t *testing.T) {
	tests := []struct {
		header string
		want   string
		ok     bool
	}{
		{"Bearer abc", "abc", true},
		{"bearer abc", "abc", true},
		{"BEARER abc", "", false}, // only the two documented spellings
		{"Bearer ", "", false},
		{"Bearer", "", false},
		{"Basic abc", "", false},
		{"", "", false},
	}
	for _, tc := range tests {
		r := httptest.NewRequest("GET", "/", nil)
		if tc.header != "" {
			r.Header.Set("Authorization", tc.header)
		}
		got, ok := bearer(r)
		if got != tc.want || ok != tc.ok {
			t.Errorf("bearer(%q) = %q,%v; want %q,%v", tc.header, got, ok, tc.want, tc.ok)
		}
	}
}

func TestConstantTimeEqual(t *testing.T) {
	if !constantTimeEqual("abc", "abc") || constantTimeEqual("abc", "abd") || constantTimeEqual("abc", "ab") {
		t.Error("basic comparison wrong")
	}
	if constantTimeEqual("", "") {
		t.Error("an empty expected token must never match")
	}
}

func TestSafeMethod(t *testing.T) {
	for m, want := range map[string]bool{"GET": true, "HEAD": true, "OPTIONS": true, "POST": false, "PUT": false, "PATCH": false, "DELETE": false, "get": false} {
		if safeMethod(m) != want {
			t.Errorf("safeMethod(%q) != %v", m, want)
		}
	}
}

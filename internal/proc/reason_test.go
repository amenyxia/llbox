package proc

import (
	"errors"
	"strings"
	"testing"
)

func TestExitedErrorReason(t *testing.T) {
	cases := []struct {
		tail []string
		want string
	}{
		{[]string{
			"0.00.000.545 I srv  llama_server: initializing ...",
			"0.00.003.573 W srv  server_setup: security: no API key is set",
			"0.00.005.128 E gguf_init_from_file: failed to open GGUF file '/m/x.gguf' (No such file or directory)",
			"0.00.005.163 E llama_model_load: error loading model",
		}, "gguf_init_from_file: failed to open GGUF file '/m/x.gguf' (No such file or directory)"},
		{[]string{"loading", "CUDA error: out of memory", "Traceback"}, "CUDA error: out of memory"},
		{[]string{"Traceback (most recent call last):", "  File x", "ValueError: bad"}, "Traceback (most recent call last):"},
		{[]string{"[2026-12-01 10:00:00] starting", "bye"}, ""},
	}
	for _, c := range cases {
		e := &ExitedError{Name: "x", Exit: errors.New("exit status 1"), Tail: c.tail}
		if got := e.Reason(); got != c.want {
			t.Errorf("Reason(%q) = %q, want %q", c.tail, got, c.want)
		}
	}
}

func TestReasonBadGGUF(t *testing.T) {
	e := &ExitedError{Tail: []string{
		"0.00.052.525 I srv    load_model: loading model '/m/junk.gguf'",
		"0.00.052.632 E gguf_init_from_reader: invalid magic characters: '?,??', expected 'GGUF'",
		"0.00.052.708 E llama_model_load: error loading model: llama_model_loader: failed to load model from /m/junk.gguf",
	}}
	if r := e.Reason(); !strings.Contains(r, "invalid magic") {
		t.Fatalf("reason = %q", r)
	}
}

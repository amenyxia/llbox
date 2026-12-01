package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/proc"
)

func TestStartFailure(t *testing.T) {
	ee := &proc.ExitedError{Name: "x", Exit: errors.New("exit status 1"), Tail: []string{
		"0.00.004 I srv  llama_server: initializing",
		"0.00.052 E gguf_init_from_reader: invalid magic characters: '?,??', expected 'GGUF'",
		"0.00.053 E llama_model_load: error loading model",
	}}
	msg, out := startFailure(ee)
	if !strings.HasPrefix(msg, "The engine stopped while starting (exit status 1): ") || strings.Contains(msg, "\n") {
		t.Fatalf("msg = %q", msg)
	}
	if !strings.Contains(out, "invalid magic") || strings.Count(out, "\n") != 2 {
		t.Fatalf("output = %q", out)
	}
	if msg, out := startFailure(errors.New("timed out")); msg != "timed out" || out != "" {
		t.Fatalf("plain error: %q %q", msg, out)
	}
}

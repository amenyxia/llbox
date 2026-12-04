package share

import (
	"strings"
	"testing"
)

func TestSanitizeRedactsLlboxAPIKeys(t *testing.T) {
	liveKey := "llb_abc123def456_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-abc"
	b := &Bundle{
		Recipe: "env:\n  API: " + liveKey + "\n",
		Note:   "Use key " + liveKey + " to test",
		Models: []ModelConfig{{
			ID:     "qwen",
			Name:   "qwen",
			Params: map[string]string{"custom-header": liveKey},
		}},
	}
	Sanitize(b)
	if strings.Contains(b.Recipe, "llb_") {
		t.Fatalf("recipe leaked llb_ key: %s", b.Recipe)
	}
	if strings.Contains(b.Note, "llb_") {
		t.Fatalf("note leaked llb_ key: %s", b.Note)
	}
	if _, ok := b.Models[0].Params["custom-header"]; ok {
		t.Fatalf("param leaked llb_ key: %+v", b.Models[0].Params)
	}
}

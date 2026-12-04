package detect

import (
	"context"
	"testing"
	"time"
)

func TestTelemetrySamplerCachesAndSamples(t *testing.T) {
	s := NewTelemetrySampler(500 * time.Millisecond)
	first := s.Sample(context.Background())
	if first.SampledAt.IsZero() {
		t.Fatal("expected non-zero SampledAt")
	}
	if first.CPU.Cores <= 0 {
		t.Fatalf("expected CPU cores > 0, got %d", first.CPU.Cores)
	}
	second := s.Sample(context.Background())
	if !second.SampledAt.Equal(first.SampledAt) {
		t.Fatalf("expected cached sample within TTL: %v != %v", second.SampledAt, first.SampledAt)
	}
}

func TestParseFloatOpt(t *testing.T) {
	if v, err := parseFloatOpt(" 42.5 "); err != nil || v != 42.5 {
		t.Fatalf("want 42.5, got %v %v", v, err)
	}
	for _, bad := range []string{"", "N/A", "[Not Supported]"} {
		if _, err := parseFloatOpt(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

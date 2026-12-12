package detect

import (
	"context"
	"encoding/json"
	"math"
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

func TestParseNvidiaMultiGPUAttribution(t *testing.T) {
	gpuRaw := `
0, GPU-aaaa-0000, NVIDIA GeForce RTX 4090, 45, 10240, 24564, 62, 220.5
1, GPU-bbbb-1111, NVIDIA GeForce RTX 3090, 10, 4096, 24576, 48, 110.0
`
	gpus, uuidToIdx := parseNvidiaGPUs(gpuRaw)
	if len(gpus) != 2 {
		t.Fatalf("expected 2 GPUs, got %d", len(gpus))
	}
	if gpus[0].Index != 0 || gpus[1].Index != 1 {
		t.Fatalf("unexpected GPU indices: %+v", gpus)
	}
	if uuidToIdx["GPU-aaaa-0000"] != 0 || uuidToIdx["GPU-bbbb-1111"] != 1 {
		t.Fatalf("unexpected uuid map: %+v", uuidToIdx)
	}

	procRaw := `
GPU-bbbb-1111, 101, /usr/bin/llama-server, 2048
GPU-aaaa-0000, 202, C:\Program Files\vllm.exe, 8192
GPU-unknown-9999, 303, python3, 4096
GPU-aaaa-0000, 404, worker-a, 1024
GPU-bbbb-1111, 505, worker-b, 512
GPU-aaaa-0000, 606, worker-c, 256
`
	procs := parseNvidiaProcs(procRaw, uuidToIdx)
	if len(procs) != 5 {
		t.Fatalf("expected top 5 GPU procs, got %d", len(procs))
	}
	// Sorted by VRAM bytes descending: 8192 (GPU 0), 4096 (unknown -> -1), 2048 (GPU 1), 1024 (GPU 0), 512 (GPU 1).
	want := []struct {
		pid   int
		gpuID int
		name  string
		mib   uint64
	}{
		{202, 0, "vllm.exe", 8192},
		{303, -1, "python3", 4096},
		{101, 1, "llama-server", 2048},
		{404, 0, "worker-a", 1024},
		{505, 1, "worker-b", 512},
	}
	for i, w := range want {
		p := procs[i]
		if p.PID != w.pid || p.GPUID != w.gpuID || p.Name != w.name || p.Bytes != w.mib*1024*1024 {
			t.Fatalf("proc[%d] = %+v, want pid=%d gpu_id=%d name=%q bytes=%d", i, p, w.pid, w.gpuID, w.name, w.mib*1024*1024)
		}
	}

	b, err := json.Marshal(procs[0])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["gpu_id"] != float64(0) {
		t.Fatalf("expected gpu_id=0 in JSON even for GPU 0, got %v", m["gpu_id"])
	}
}

func TestProcStatMaxCorePercent(t *testing.T) {
	snap1 := `cpu  100 0 0 300 0 0 0 0 0 0
cpu0 100 0 0 0 0 0 0 0 0 0
cpu1 0 0 0 100 0 0 0 0 0 0
cpu2 0 0 0 100 0 0 0 0 0 0
cpu3 0 0 0 100 0 0 0 0 0 0
intr 12345 0
`
	// Core 0 does 100 busy jiffies; cores 1..3 stay completely idle (100 idle jiffies each).
	snap2 := `cpu  200 0 0 600 0 0 0 0 0 0
cpu0 200 0 0 0 0 0 0 0 0 0
cpu1 0 0 0 200 0 0 0 0 0 0
cpu2 0 0 0 200 0 0 0 0 0 0
cpu3 0 0 0 200 0 0 0 0 0 0
intr 12399 0
`
	s := NewTelemetrySampler(time.Second)

	t1, c1, ok := parseProcStat(snap1)
	if !ok || len(c1) != 4 {
		t.Fatalf("expected valid snap1 with 4 cores, got ok=%v len=%d", ok, len(c1))
	}
	var cpu1 CPUTelemetry
	s.applyProcStat(&cpu1, t1, c1)
	if cpu1.Percent != nil || cpu1.MaxCorePercent != 0 {
		t.Fatalf("expected no delta on first sample, got %+v", cpu1)
	}

	t2, c2, ok := parseProcStat(snap2)
	if !ok || len(c2) != 4 {
		t.Fatalf("expected valid snap2 with 4 cores, got ok=%v len=%d", ok, len(c2))
	}
	var cpu2 CPUTelemetry
	s.applyProcStat(&cpu2, t2, c2)
	if cpu2.Percent == nil || math.Abs(*cpu2.Percent-25.0) > 0.01 {
		t.Fatalf("expected total CPU ~25%%, got %v", cpu2.Percent)
	}
	if math.Abs(cpu2.MaxCorePercent-100.0) > 0.01 {
		t.Fatalf("expected max_core_percent ~100%%, got %v", cpu2.MaxCorePercent)
	}
}

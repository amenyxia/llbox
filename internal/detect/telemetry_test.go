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
	if len(first.History) != 1 {
		t.Fatalf("expected 1 history point on first sample, got %d", len(first.History))
	}
	second := s.Sample(context.Background())
	if !second.SampledAt.Equal(first.SampledAt) {
		t.Fatalf("expected cached sample within TTL: %v != %v", second.SampledAt, first.SampledAt)
	}
	if len(second.History) != 1 {
		t.Fatalf("expected cached sample to keep history length 1, got %d", len(second.History))
	}
}

func TestTelemetrySamplerHistoryRingBuffer(t *testing.T) {
	s := NewTelemetrySampler(time.Hour)
	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	const total = telemetryHistoryCap + 25
	var last Telemetry
	for i := 0; i < total; i++ {
		ts := base.Add(time.Duration(i) * 3 * time.Second)
		gpu0Util := float64(i % 100)
		var cpu CPUTelemetry
		if i%2 == 0 {
			pct := float64(i % 100)
			cpu = CPUTelemetry{Percent: &pct, Cores: 4}
		} else {
			// Exercise clamped load_1 / cores * 100 fallback (i=63 -> 6.3/4*100 = 157.5 -> clamped to 100).
			load := float64(i) * 0.1
			cpu = CPUTelemetry{Load1: &load, Cores: 4}
		}

		last = s.record(Telemetry{
			SampledAt: ts,
			CPU:       cpu,
			Memory:    MemTelemetry{Percent: float64(i%80) + 10},
			GPUs: []GPUTelemetry{
				{Index: 0, UtilPercent: &gpu0Util, VRAMUsed: 100, VRAMTotal: 1000},
				{Index: 1, UtilPercent: nil, VRAMUsed: uint64(i % 100), VRAMTotal: 100}, // VRAM % fallback
			},
		})
	}

	if len(last.History) != telemetryHistoryCap {
		t.Fatalf("expected history capped at %d, got %d", telemetryHistoryCap, len(last.History))
	}

	firstIdx := total - telemetryHistoryCap
	for j, pt := range last.History {
		idx := firstIdx + j
		wantTS := base.Add(time.Duration(idx) * 3 * time.Second).Format(time.RFC3339Nano)
		if pt.SampledAt != wantTS {
			t.Fatalf("history[%d].SampledAt = %q, want %q", j, pt.SampledAt, wantTS)
		}
		if pt.CPU == nil {
			t.Fatalf("history[%d].CPU is nil", j)
		}
		if idx%2 == 0 {
			if math.Abs(*pt.CPU-float64(idx%100)) > 1e-6 {
				t.Fatalf("history[%d].CPU = %v, want %d", j, *pt.CPU, idx%100)
			}
		} else {
			wantCPU := math.Min(100, (float64(idx)*0.1/4.0)*100.0)
			if math.Abs(*pt.CPU-wantCPU) > 1e-6 {
				t.Fatalf("history[%d].CPU fallback = %v, want %v", j, *pt.CPU, wantCPU)
			}
		}
		wantRAM := float64(idx%80) + 10
		if math.Abs(pt.RAM-wantRAM) > 1e-6 {
			t.Fatalf("history[%d].RAM = %v, want %v", j, pt.RAM, wantRAM)
		}
		if math.Abs(pt.GPUs[0]-float64(idx%100)) > 1e-6 {
			t.Fatalf("history[%d].GPUs[0] = %v, want %d", j, pt.GPUs[0], idx%100)
		}
		if math.Abs(pt.GPUs[1]-float64(idx%100)) > 1e-6 {
			t.Fatalf("history[%d].GPUs[1] = %v, want %d", j, pt.GPUs[1], idx%100)
		}
	}

	// Verify immutability: mutating returned History slice, CPU pointer, and GPUs map
	// must not affect subsequent Sample() calls (even within TTL cache).
	s.mu.Lock()
	s.cachedAt = time.Now()
	s.mu.Unlock()

	origRAM := last.History[0].RAM
	origCPU := *last.History[0].CPU
	origGPU0 := last.History[0].GPUs[0]

	last.History[0].RAM = 99.9
	*last.History[0].CPU = 99.9
	last.History[0].GPUs[0] = 99.9
	last.History[0].GPUs[99] = 42.0
	last.History[1] = TelemetryPoint{SampledAt: "tampered", RAM: 1}

	again := s.Sample(context.Background())
	if len(again.History) != telemetryHistoryCap {
		t.Fatalf("expected %d points after mutation, got %d", telemetryHistoryCap, len(again.History))
	}
	if again.History[0].RAM != origRAM || *again.History[0].CPU != origCPU || again.History[0].GPUs[0] != origGPU0 {
		t.Fatalf("ring buffer mutated through returned slice: got %+v", again.History[0])
	}
	if _, ok := again.History[0].GPUs[99]; ok {
		t.Fatalf("ring buffer GPUs map mutated through returned slice")
	}
	if again.History[1].SampledAt == "tampered" {
		t.Fatalf("ring buffer element mutated through returned slice")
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

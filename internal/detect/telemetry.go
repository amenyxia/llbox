package detect

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Telemetry is a live snapshot of host resource utilization and top processes.
type Telemetry struct {
	SampledAt time.Time      `json:"sampled_at"`
	CPU       CPUTelemetry   `json:"cpu"`
	Memory    MemTelemetry   `json:"memory"`
	GPUs      []GPUTelemetry `json:"gpus"`
	TopCPU    []ProcSample   `json:"top_cpu"`
	TopMemory []ProcSample   `json:"top_memory"`
	TopGPU    []ProcSample   `json:"top_gpu"`
}

type CPUTelemetry struct {
	Percent *float64 `json:"percent,omitempty"` // 0..100 when available
	Load1   *float64 `json:"load_1,omitempty"`
	Cores   int      `json:"cores"`
}

type MemTelemetry struct {
	UsedBytes  uint64  `json:"used_bytes"`
	TotalBytes uint64  `json:"total_bytes"`
	Percent    float64 `json:"percent"`
}

type GPUTelemetry struct {
	Index       int      `json:"index"`
	Vendor      string   `json:"vendor"`
	Name        string   `json:"name"`
	UtilPercent *float64 `json:"util_percent,omitempty"`
	VRAMUsed    uint64   `json:"vram_used_bytes"`
	VRAMTotal   uint64   `json:"vram_total_bytes"`
	TempC       *float64 `json:"temp_c,omitempty"`
	PowerW      *float64 `json:"power_w,omitempty"`
}

type ProcSample struct {
	PID     int     `json:"pid"`
	Name    string  `json:"name"`
	Percent float64 `json:"percent,omitempty"`
	Bytes   uint64  `json:"bytes,omitempty"`
}

// TelemetrySampler samples live host telemetry with a short TTL cache so
// dashboard polling never hammers nvidia-smi or /proc.
type TelemetrySampler struct {
	ttl time.Duration

	mu       sync.Mutex
	cachedAt time.Time
	cached   Telemetry

	// Previous CPU jiffies for delta utilization calculation on Linux.
	prevIdle  uint64
	prevTotal uint64
	hasPrev   bool
}

// NewTelemetrySampler creates a sampler with ttl (default 1.5s).
func NewTelemetrySampler(ttl time.Duration) *TelemetrySampler {
	if ttl <= 0 {
		ttl = 1500 * time.Millisecond
	}
	return &TelemetrySampler{ttl: ttl}
}

// Sample returns a cached or fresh live telemetry snapshot.
func (s *TelemetrySampler) Sample(ctx context.Context) Telemetry {
	s.mu.Lock()
	if !s.cachedAt.IsZero() && time.Since(s.cachedAt) < s.ttl {
		out := s.cached
		s.mu.Unlock()
		return out
	}
	s.mu.Unlock()

	t := s.collect(ctx)

	s.mu.Lock()
	s.cached = t
	s.cachedAt = t.SampledAt
	s.mu.Unlock()
	return t
}

func (s *TelemetrySampler) collect(ctx context.Context) Telemetry {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := Telemetry{
		SampledAt: time.Now().UTC(),
		GPUs:      []GPUTelemetry{},
		TopCPU:    []ProcSample{},
		TopMemory: []ProcSample{},
		TopGPU:    []ProcSample{},
	}
	out.CPU, out.Memory = s.sampleHost(ctx)
	gpus, topGPU := sampleGPUs(ctx)
	if len(gpus) > 0 {
		out.GPUs = gpus
	}
	if len(topGPU) > 0 {
		out.TopGPU = topGPU
	}
	topCPU, topMem := sampleTopProcs(ctx)
	if len(topCPU) > 0 {
		out.TopCPU = topCPU
	}
	if len(topMem) > 0 {
		out.TopMemory = topMem
	}
	return out
}

func sampleGPUs(ctx context.Context) ([]GPUTelemetry, []ProcSample) {
	if gpus, ok := sampleNvidiaGPUs(ctx); ok {
		return gpus, sampleNvidiaProcs(ctx)
	}
	if gpus, ok := sampleROCmGPUs(ctx); ok {
		return gpus, nil
	}
	return nil, nil
}

func sampleNvidiaGPUs(ctx context.Context) ([]GPUTelemetry, bool) {
	cmd := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
		"--format=csv,noheader,nounits")
	raw, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var out []GPUTelemetry
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 5 {
			continue
		}
		idx, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
		g := GPUTelemetry{
			Index:  idx,
			Vendor: "nvidia",
			Name:   strings.TrimSpace(parts[1]),
		}
		if v, err := parseFloatOpt(parts[2]); err == nil {
			g.UtilPercent = &v
		}
		if usedMiB, err := parseFloatOpt(parts[3]); err == nil {
			g.VRAMUsed = uint64(usedMiB * 1024 * 1024)
		}
		if totalMiB, err := parseFloatOpt(parts[4]); err == nil {
			g.VRAMTotal = uint64(totalMiB * 1024 * 1024)
		}
		if len(parts) > 5 {
			if v, err := parseFloatOpt(parts[5]); err == nil {
				g.TempC = &v
			}
		}
		if len(parts) > 6 {
			if v, err := parseFloatOpt(parts[6]); err == nil {
				g.PowerW = &v
			}
		}
		out = append(out, g)
	}
	return out, len(out) > 0
}

func sampleNvidiaProcs(ctx context.Context) []ProcSample {
	cmd := exec.CommandContext(ctx, "nvidia-smi",
		"--query-compute-apps=pid,process_name,used_memory",
		"--format=csv,noheader,nounits")
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	var out []ProcSample
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 3 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(parts[1])
		if i := strings.LastIndexAny(name, `/\`); i >= 0 {
			name = name[i+1:]
		}
		mib, err := parseFloatOpt(parts[2])
		if err != nil {
			continue
		}
		out = append(out, ProcSample{
			PID:   pid,
			Name:  name,
			Bytes: uint64(mib * 1024 * 1024),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func sampleROCmGPUs(ctx context.Context) ([]GPUTelemetry, bool) {
	cmd := exec.CommandContext(ctx, "rocm-smi", "--showuse", "--showmeminfo", "vram", "--showtemp", "--showproductname", "--json")
	raw, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var doc map[string]map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &doc); err != nil {
		return nil, false
	}
	keys := make([]string, 0, len(doc))
	for k := range doc {
		if strings.HasPrefix(strings.ToLower(k), "card") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []GPUTelemetry
	for i, k := range keys {
		m := doc[k]
		g := GPUTelemetry{Index: i, Vendor: "amd", Name: k}
		if n, _ := m["Card series"].(string); n != "" {
			g.Name = n
		}
		if s, ok := m["GPU use (%)"].(string); ok {
			if v, err := parseFloatOpt(s); err == nil {
				g.UtilPercent = &v
			}
		}
		if s, ok := m["VRAM Total Memory (B)"].(string); ok {
			if v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64); err == nil {
				g.VRAMTotal = v
			}
		}
		if s, ok := m["VRAM Total Used Memory (B)"].(string); ok {
			if v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64); err == nil {
				g.VRAMUsed = v
			}
		}
		out = append(out, g)
	}
	return out, len(out) > 0
}

func parseFloatOpt(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, "N/A") || strings.Contains(s, "Not Supported") {
		return 0, strconv.ErrSyntax
	}
	return strconv.ParseFloat(s, 64)
}

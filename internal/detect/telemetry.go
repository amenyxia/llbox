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
	SampledAt time.Time        `json:"sampled_at"`
	CPU       CPUTelemetry     `json:"cpu"`
	Memory    MemTelemetry     `json:"memory"`
	GPUs      []GPUTelemetry   `json:"gpus"`
	TopCPU    []ProcSample     `json:"top_cpu"`
	TopMemory []ProcSample     `json:"top_memory"`
	TopGPU    []GPUProc        `json:"top_gpu"`
	History   []TelemetryPoint `json:"history,omitempty"`
}

// TelemetryPoint is a compact historical sample stored in the in-memory ring buffer.
type TelemetryPoint struct {
	SampledAt string          `json:"sampled_at"`
	CPU       *float64        `json:"cpu,omitempty"`
	RAM       float64         `json:"ram"`
	GPUs      map[int]float64 `json:"gpus,omitempty"` // gpu index -> util_percent (or vram % if util is nil)
}

type CPUTelemetry struct {
	Percent        *float64 `json:"percent,omitempty"` // 0..100 when available
	MaxCorePercent float64  `json:"max_core_percent,omitempty"`
	Load1          *float64 `json:"load_1,omitempty"`
	Cores          int      `json:"cores"`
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

// GPUProc is a process using GPU compute/VRAM, attributed to a GPU index
// (-1 when the owning GPU is unknown). InstanceID is populated by the node
// when the process (or an ancestor) belongs to a running engine instance.
type GPUProc struct {
	GPUID      int     `json:"gpu_id"`
	PID        int     `json:"pid"`
	Name       string  `json:"name"`
	Percent    float64 `json:"percent,omitempty"`
	Bytes      uint64  `json:"bytes,omitempty"`
	InstanceID string  `json:"instance_id,omitempty"`
}

type cpuJiffies struct {
	idle  uint64
	total uint64
}

const telemetryHistoryCap = 100 // ~5 minutes at 3s sampling

// TelemetrySampler samples live host telemetry with a short TTL cache so
// dashboard polling never hammers nvidia-smi or /proc.
type TelemetrySampler struct {
	ttl time.Duration

	mu       sync.Mutex
	cachedAt time.Time
	cached   Telemetry

	history [telemetryHistoryCap]TelemetryPoint
	histPos int
	histLen int

	// Previous CPU jiffies for delta utilization calculation on Linux.
	prevIdle  uint64
	prevTotal uint64
	prevCores map[string]cpuJiffies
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
		out.History = s.copyHistoryLocked()
		s.mu.Unlock()
		return out
	}
	s.mu.Unlock()

	return s.record(s.collect(ctx))
}

func (s *TelemetrySampler) record(t Telemetry) Telemetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cached = t
	s.cachedAt = t.SampledAt
	s.appendHistoryLocked(makeTelemetryPoint(t))
	t.History = s.copyHistoryLocked()
	return t
}

func (s *TelemetrySampler) appendHistoryLocked(pt TelemetryPoint) {
	s.history[s.histPos] = pt
	s.histPos = (s.histPos + 1) % telemetryHistoryCap
	if s.histLen < telemetryHistoryCap {
		s.histLen++
	}
}

func (s *TelemetrySampler) copyHistoryLocked() []TelemetryPoint {
	if s.histLen == 0 {
		return nil
	}
	out := make([]TelemetryPoint, s.histLen)
	start := (s.histPos - s.histLen + telemetryHistoryCap) % telemetryHistoryCap
	for i := 0; i < s.histLen; i++ {
		pt := s.history[(start+i)%telemetryHistoryCap]
		if pt.CPU != nil {
			v := *pt.CPU
			pt.CPU = &v
		}
		if pt.GPUs != nil {
			gpus := make(map[int]float64, len(pt.GPUs))
			for k, v := range pt.GPUs {
				gpus[k] = v
			}
			pt.GPUs = gpus
		}
		out[i] = pt
	}
	return out
}

func makeTelemetryPoint(t Telemetry) TelemetryPoint {
	pt := TelemetryPoint{
		SampledAt: t.SampledAt.UTC().Format(time.RFC3339Nano),
		RAM:       clampPercent(t.Memory.Percent),
	}
	if t.CPU.Percent != nil {
		v := clampPercent(*t.CPU.Percent)
		pt.CPU = &v
	} else if t.CPU.Load1 != nil && t.CPU.Cores > 0 {
		v := clampPercent((*t.CPU.Load1 / float64(t.CPU.Cores)) * 100.0)
		pt.CPU = &v
	}
	if len(t.GPUs) > 0 {
		gpus := make(map[int]float64, len(t.GPUs))
		for _, g := range t.GPUs {
			if g.UtilPercent != nil {
				gpus[g.Index] = clampPercent(*g.UtilPercent)
			} else if g.VRAMTotal > 0 {
				gpus[g.Index] = clampPercent(float64(g.VRAMUsed) / float64(g.VRAMTotal) * 100.0)
			} else {
				gpus[g.Index] = 0
			}
		}
		pt.GPUs = gpus
	}
	return pt
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func (s *TelemetrySampler) collect(ctx context.Context) Telemetry {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := Telemetry{
		SampledAt: time.Now().UTC(),
		GPUs:      []GPUTelemetry{},
		TopCPU:    []ProcSample{},
		TopMemory: []ProcSample{},
		TopGPU:    []GPUProc{},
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

func sampleGPUs(ctx context.Context) ([]GPUTelemetry, []GPUProc) {
	if gpus, uuidToIdx, ok := sampleNvidiaGPUs(ctx); ok {
		return gpus, sampleNvidiaProcs(ctx, uuidToIdx)
	}
	if gpus, ok := sampleROCmGPUs(ctx); ok {
		return gpus, nil
	}
	return nil, nil
}

func sampleNvidiaGPUs(ctx context.Context) ([]GPUTelemetry, map[string]int, bool) {
	cmd := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=index,uuid,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
		"--format=csv,noheader,nounits")
	raw, err := cmd.Output()
	if err != nil {
		return nil, nil, false
	}
	gpus, uuidToIdx := parseNvidiaGPUs(string(raw))
	return gpus, uuidToIdx, len(gpus) > 0
}

func parseNvidiaGPUs(raw string) ([]GPUTelemetry, map[string]int) {
	var out []GPUTelemetry
	uuidToIdx := make(map[string]int)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 6 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err == nil {
			if uuid := strings.TrimSpace(parts[1]); uuid != "" {
				uuidToIdx[uuid] = idx
			}
		}
		g := GPUTelemetry{
			Index:  idx,
			Vendor: "nvidia",
			Name:   strings.TrimSpace(parts[2]),
		}
		if v, err := parseFloatOpt(parts[3]); err == nil {
			g.UtilPercent = &v
		}
		if usedMiB, err := parseFloatOpt(parts[4]); err == nil {
			g.VRAMUsed = uint64(usedMiB * 1024 * 1024)
		}
		if totalMiB, err := parseFloatOpt(parts[5]); err == nil {
			g.VRAMTotal = uint64(totalMiB * 1024 * 1024)
		}
		if len(parts) > 6 {
			if v, err := parseFloatOpt(parts[6]); err == nil {
				g.TempC = &v
			}
		}
		if len(parts) > 7 {
			if v, err := parseFloatOpt(parts[7]); err == nil {
				g.PowerW = &v
			}
		}
		out = append(out, g)
	}
	return out, uuidToIdx
}

func sampleNvidiaProcs(ctx context.Context, uuidToIdx map[string]int) []GPUProc {
	cmd := exec.CommandContext(ctx, "nvidia-smi",
		"--query-compute-apps=gpu_uuid,pid,process_name,used_memory",
		"--format=csv,noheader,nounits")
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseNvidiaProcs(string(raw), uuidToIdx)
}

func parseNvidiaProcs(raw string, uuidToIdx map[string]int) []GPUProc {
	var out []GPUProc
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 4 {
			continue
		}
		gpuUUID := strings.TrimSpace(parts[0])
		pid, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(parts[2])
		if i := strings.LastIndexAny(name, `/\`); i >= 0 {
			name = name[i+1:]
		}
		mib, err := parseFloatOpt(parts[3])
		if err != nil {
			continue
		}
		gpuID := -1
		if idx, ok := uuidToIdx[gpuUUID]; ok {
			gpuID = idx
		}
		out = append(out, GPUProc{
			GPUID: gpuID,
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

func parseProcStat(data string) (total cpuJiffies, cores map[string]cpuJiffies, ok bool) {
	cores = make(map[string]cpuJiffies)
	for _, line := range strings.Split(data, "\n") {
		if !strings.HasPrefix(line, "cpu") {
			if ok {
				break
			}
			continue
		}
		fields := strings.Fields(line)
		j, valid := parseCPUFields(fields)
		if !valid {
			continue
		}
		if fields[0] == "cpu" {
			total = j
			ok = true
		} else if len(fields[0]) > 3 {
			if _, err := strconv.Atoi(fields[0][3:]); err == nil {
				cores[fields[0]] = j
			}
		}
	}
	return total, cores, ok
}

func parseCPUFields(fields []string) (cpuJiffies, bool) {
	if len(fields) < 5 {
		return cpuJiffies{}, false
	}
	var j cpuJiffies
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		j.total += v
		if i == 4 || i == 5 { // idle + iowait
			j.idle += v
		}
	}
	return j, j.total > 0
}

func calcCPUPercent(prev, cur cpuJiffies) (float64, bool) {
	if cur.total <= prev.total {
		return 0, false
	}
	dt := float64(cur.total - prev.total)
	var di float64
	if cur.idle > prev.idle {
		di = float64(cur.idle - prev.idle)
	}
	pct := (1.0 - di/dt) * 100.0
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func (s *TelemetrySampler) applyProcStat(cpu *CPUTelemetry, total cpuJiffies, cores map[string]cpuJiffies) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasPrev {
		if pct, ok := calcCPUPercent(cpuJiffies{idle: s.prevIdle, total: s.prevTotal}, total); ok {
			cpu.Percent = &pct
		}
		var maxCore float64
		for name, cur := range cores {
			prev, exists := s.prevCores[name]
			if !exists {
				continue
			}
			if pct, ok := calcCPUPercent(prev, cur); ok && pct > maxCore {
				maxCore = pct
			}
		}
		cpu.MaxCorePercent = maxCore
	}
	s.prevIdle, s.prevTotal = total.idle, total.total
	s.prevCores = cores
	s.hasPrev = true
}

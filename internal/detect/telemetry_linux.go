//go:build linux

package detect

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func (s *TelemetrySampler) sampleHost(_ context.Context) (CPUTelemetry, MemTelemetry) {
	cpu := CPUTelemetry{Cores: runtime.NumCPU()}
	if idle, total, ok := readProcStat(); ok {
		s.mu.Lock()
		if s.hasPrev && total > s.prevTotal {
			dt := float64(total - s.prevTotal)
			di := float64(idle - s.prevIdle)
			pct := (1.0 - di/dt) * 100.0
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			cpu.Percent = &pct
		}
		s.prevIdle, s.prevTotal, s.hasPrev = idle, total, true
		s.mu.Unlock()
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if fields := strings.Fields(string(b)); len(fields) > 0 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				cpu.Load1 = &v
			}
		}
	}
	mem := readProcMeminfo()
	return cpu, mem
}

func readProcStat() (idle, total uint64, ok bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}
	return idle, total, total > 0
}

func readProcMeminfo() MemTelemetry {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return MemTelemetry{}
	}
	var totalKB, availKB, freeKB, buffersKB, cachedKB uint64
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
		case "MemFree:":
			freeKB = v
		case "Buffers:":
			buffersKB = v
		case "Cached:":
			cachedKB = v
		}
	}
	if totalKB == 0 {
		return MemTelemetry{}
	}
	if availKB == 0 {
		availKB = freeKB + buffersKB + cachedKB
	}
	if availKB > totalKB {
		availKB = totalKB
	}
	usedKB := totalKB - availKB
	return MemTelemetry{
		UsedBytes:  usedKB * 1024,
		TotalBytes: totalKB * 1024,
		Percent:    float64(usedKB) / float64(totalKB) * 100.0,
	}
}

func sampleTopProcs(ctx context.Context) (topCPU, topMem []ProcSample) {
	cmd := exec.CommandContext(ctx, "ps", "-eo", "pid=,pcpu=,rss=,comm=")
	raw, err := cmd.Output()
	if err != nil {
		return nil, nil
	}
	var all []ProcSample
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		pcpu, _ := strconv.ParseFloat(fields[1], 64)
		rssKB, _ := strconv.ParseUint(fields[2], 10, 64)
		name := strings.Join(fields[3:], " ")
		all = append(all, ProcSample{
			PID:     pid,
			Name:    name,
			Percent: pcpu,
			Bytes:   rssKB * 1024,
		})
	}
	byCPU := make([]ProcSample, len(all))
	copy(byCPU, all)
	sort.Slice(byCPU, func(i, j int) bool { return byCPU[i].Percent > byCPU[j].Percent })
	for _, p := range byCPU {
		if p.Percent <= 0 || len(topCPU) >= 5 {
			break
		}
		topCPU = append(topCPU, p)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Bytes > all[j].Bytes })
	for _, p := range all {
		if p.Bytes == 0 || len(topMem) >= 5 {
			break
		}
		topMem = append(topMem, p)
	}
	return topCPU, topMem
}

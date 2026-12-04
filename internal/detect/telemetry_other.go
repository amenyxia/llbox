//go:build !linux

package detect

import (
	"context"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func (s *TelemetrySampler) sampleHost(ctx context.Context) (CPUTelemetry, MemTelemetry) {
	cpu := CPUTelemetry{Cores: runtime.NumCPU()}
	if runtime.GOOS == "darwin" {
		if raw, err := exec.CommandContext(ctx, "sysctl", "-n", "vm.loadavg").Output(); err == nil {
			fields := strings.Fields(strings.Trim(string(raw), "{} \t\r\n"))
			if len(fields) > 0 {
				if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
					cpu.Load1 = &v
				}
			}
		}
		mem := sampleDarwinMem(ctx)
		return cpu, mem
	}
	return cpu, MemTelemetry{}
}

func sampleDarwinMem(ctx context.Context) MemTelemetry {
	totalRaw, err := exec.CommandContext(ctx, "sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return MemTelemetry{}
	}
	total, err := strconv.ParseUint(strings.TrimSpace(string(totalRaw)), 10, 64)
	if err != nil || total == 0 {
		return MemTelemetry{}
	}
	vmRaw, err := exec.CommandContext(ctx, "vm_stat").Output()
	if err != nil {
		return MemTelemetry{TotalBytes: total}
	}
	var pageSize uint64 = 16384
	var active, wired, compressed uint64
	for _, line := range strings.Split(string(vmRaw), "\n") {
		if strings.Contains(line, "page size of") {
			for _, f := range strings.Fields(line) {
				if v, err := strconv.ParseUint(f, 10, 64); err == nil && v >= 4096 {
					pageSize = v
					break
				}
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.Trim(strings.TrimSpace(v), "."), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Pages active":
			active = n
		case "Pages wired down":
			wired = n
		case "Pages occupied by compressor":
			compressed = n
		}
	}
	used := (active + wired + compressed) * pageSize
	if used > total {
		used = total
	}
	return MemTelemetry{
		UsedBytes:  used,
		TotalBytes: total,
		Percent:    float64(used) / float64(total) * 100.0,
	}
}

func sampleTopProcs(ctx context.Context) (topCPU, topMem []ProcSample) {
	if runtime.GOOS == "windows" {
		return nil, nil
	}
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
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		all = append(all, ProcSample{PID: pid, Name: name, Percent: pcpu, Bytes: rssKB * 1024})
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

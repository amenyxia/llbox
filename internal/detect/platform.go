package detect

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"golang.org/x/sys/cpu"
)

// fallbackFlags uses x/sys/cpu when no OS-specific source produced flags
// (Windows, or a locked-down /proc).
func fallbackFlags() []string {
	m := map[string]bool{}
	if cpu.X86.HasAVX {
		m["avx"] = true
	}
	if cpu.X86.HasAVX2 {
		m["avx2"] = true
	}
	if cpu.X86.HasAVX512F {
		m["avx512f"] = true
		m["avx512"] = true
	}
	if cpu.X86.HasAVX512BW {
		m["avx512bw"] = true
	}
	if cpu.X86.HasAVX512VL {
		m["avx512vl"] = true
	}
	if cpu.X86.HasAVX512DQ {
		m["avx512dq"] = true
	}
	if cpu.X86.HasFMA {
		m["fma"] = true
	}
	if cpu.X86.HasBMI2 {
		m["bmi2"] = true
	}
	if cpu.ARM64.HasASIMD {
		m["neon"] = true
	}
	if cpu.ARM64.HasASIMDDP {
		m["dotprod"] = true
	}
	if cpu.ARM64.HasSVE {
		m["sve"] = true
	}
	return sortedKeys(m)
}

// darwinHost fills CPU, RAM, flags, Apple/Intel GPUs and Metal.
func (d *detector) darwinHost(ctx context.Context) {
	f := d.f
	out, _, err := d.run(ctx, "sysctl", "-n", "hw.memsize", "hw.physicalcpu", "hw.logicalcpu", "machdep.cpu.brand_string")
	if err != nil {
		d.warn("sysctl: %v", err)
	}
	ram, cores, threads, brand := parseDarwinSysctl(out)
	f.RAM, f.CPU.Cores, f.CPU.Threads, f.CPU.Model = ram, cores, threads, brand

	if out, _, err := d.run(ctx, "sysctl", "hw.optional"); err != nil {
		d.warn("sysctl hw.optional: %v", err)
	} else {
		f.CPU.Flags = parseDarwinFlags(out)
	}

	var wired uint64
	if out, _, err := d.run(ctx, "sysctl", "-n", "iogpu.wired_limit_mb"); err == nil {
		if v, perr := strconv.ParseUint(strings.TrimSpace(out), 10, 64); perr == nil {
			wired = v
		}
	}

	out, found, err := d.run(ctx, "system_profiler", "SPDisplaysDataType", "-json")
	var gpus []GPU
	var metal bool
	switch {
	case !found:
		d.warn("system_profiler not found")
	case err != nil:
		d.warn("system_profiler: %v", err)
	default:
		gpus, metal, err = parseDarwinProfiler(out, f.RAM, wired)
		if err != nil {
			d.warn("system_profiler: %v", err)
		}
	}
	if len(gpus) == 0 && f.Arch == "arm64" {
		// Every Apple Silicon Mac has a Metal GPU even if the profiler failed.
		name := brand
		if name == "" {
			name = "Apple GPU"
		}
		gpus = []GPU{{Vendor: "apple", Name: name, VRAM: appleWorkingSet(f.RAM, wired), Unified: true}}
	}
	for _, g := range gpus {
		if g.Vendor == "apple" {
			metal = true
		}
	}
	f.SDK.Metal = metal
	d.addGPUs(gpus)
}

// windowsHost uses PowerShell CIM queries; it is best-effort and warns when
// PowerShell is unavailable.
func (d *detector) windowsHost(ctx context.Context) {
	const script = `$ps=@(Get-CimInstance Win32_Processor); [pscustomobject]@{Name=$ps[0].Name;Cores=($ps|Measure-Object NumberOfCores -Sum).Sum;Threads=($ps|Measure-Object NumberOfLogicalProcessors -Sum).Sum;Ram=(Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory}|ConvertTo-Json -Compress`
	out, found, err := d.run(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	if !found {
		d.warn("powershell not found; CPU/RAM details unavailable")
		return
	}
	if err != nil {
		d.warn("powershell: %v", err)
		return
	}
	var v struct {
		Name    string
		Cores   int
		Threads int
		Ram     uint64
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &v); err != nil {
		d.warn("powershell: bad JSON: %v", err)
		return
	}
	d.f.CPU.Model, d.f.CPU.Cores, d.f.CPU.Threads, d.f.RAM = strings.TrimSpace(v.Name), v.Cores, v.Threads, v.Ram
}

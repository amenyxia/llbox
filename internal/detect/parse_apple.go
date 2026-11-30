package detect

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// parseDarwinSysctl parses `sysctl -n hw.memsize hw.physicalcpu hw.logicalcpu
// machdep.cpu.brand_string` (one value per line, in that order).
func parseDarwinSysctl(out string) (ram uint64, cores, threads int, brand string) {
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	get := func(i int) string {
		if i < len(lines) {
			return strings.TrimSpace(lines[i])
		}
		return ""
	}
	ram, _ = strconv.ParseUint(get(0), 10, 64)
	cores, _ = strconv.Atoi(get(1))
	threads, _ = strconv.Atoi(get(2))
	brand = get(3)
	return
}

// darwinFlagMap maps `sysctl hw.optional` keys to exposed flag names.
var darwinFlagMap = map[string]string{
	"hw.optional.neon":             "neon",
	"hw.optional.arm.AdvSIMD":      "neon",
	"hw.optional.arm.FEAT_FP16":    "fp16",
	"hw.optional.arm.FEAT_DotProd": "dotprod",
	"hw.optional.arm.FEAT_BF16":    "bf16",
	"hw.optional.arm.FEAT_I8MM":    "i8mm",
	"hw.optional.arm.FEAT_SME":     "sme",
	"hw.optional.arm.FEAT_SME2":    "sme2",
	"hw.optional.avx1_0":           "avx",
	"hw.optional.avx2_0":           "avx2",
	"hw.optional.fma":              "fma",
	"hw.optional.f16c":             "f16c",
	"hw.optional.avx512f":          "avx512f",
	"hw.optional.avx512cd":         "avx512cd",
	"hw.optional.avx512dq":         "avx512dq",
	"hw.optional.avx512bw":         "avx512bw",
	"hw.optional.avx512vl":         "avx512vl",
	"hw.optional.avx512vbmi":       "avx512vbmi",
	"hw.optional.sse4_2":           "sse4_2",
	"hw.optional.bmi1":             "bmi1",
	"hw.optional.bmi2":             "bmi2",
}

// parseDarwinFlags parses `sysctl hw.optional` ("key: value" lines).
func parseDarwinFlags(out string) []string {
	flags := map[string]bool{}
	for _, ln := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(ln, ":")
		if !ok || strings.TrimSpace(v) != "1" {
			continue
		}
		if f, ok := darwinFlagMap[strings.TrimSpace(k)]; ok {
			flags[f] = true
		}
	}
	if flags["avx512f"] {
		flags["avx512"] = true
	}
	return sortedKeys(flags)
}

// appleWorkingSet estimates the recommended GPU working set. An explicit
// iogpu.wired_limit_mb wins; otherwise macOS defaults to roughly 75% of RAM
// on large machines and about two thirds on smaller ones.
func appleWorkingSet(ram, wiredLimitMB uint64) uint64 {
	if wiredLimitMB > 0 {
		return wiredLimitMB * mib
	}
	if ram >= 64*gib {
		return ram / 100 * 75
	}
	return ram / 100 * 66
}

// parseDarwinProfiler parses `system_profiler SPDisplaysDataType -json`.
// metal reports whether any listed GPU advertises Metal support.
func parseDarwinProfiler(out string, ram, wiredLimitMB uint64) (gpus []GPU, metal bool, err error) {
	var root struct {
		Displays []map[string]any `json:"SPDisplaysDataType"`
	}
	if err := json.Unmarshal([]byte(out), &root); err != nil {
		return nil, false, fmt.Errorf("bad JSON: %w", err)
	}
	for _, e := range root.Displays {
		if t := anyStr(e["sppci_device_type"]); t != "" && !strings.Contains(t, "gpu") {
			continue
		}
		name := anyStr(e["sppci_model"])
		if name == "" {
			name = anyStr(e["_name"])
		}
		vl := strings.ToLower(anyStr(e["spdisplays_vendor"]) + " " + name)
		g := GPU{Index: len(gpus), Name: name}
		switch {
		case strings.Contains(vl, "apple"):
			g.Vendor, g.Unified = "apple", true
			g.VRAM = appleWorkingSet(ram, wiredLimitMB)
		case strings.Contains(vl, "amd"), strings.Contains(vl, "ati"), strings.Contains(vl, "radeon"):
			g.Vendor = "amd"
		case strings.Contains(vl, "intel"):
			g.Vendor = "intel"
		case strings.Contains(vl, "nvidia"):
			g.Vendor = "nvidia"
		default:
			continue
		}
		if g.Vendor != "apple" {
			if s := anyStr(e["spdisplays_vram"]); s != "" {
				g.VRAM = parseSizeString(s)
			} else if s := anyStr(e["spdisplays_vram_shared"]); s != "" {
				g.VRAM, g.Unified = parseSizeString(s), true
			}
		}
		if anyStr(e["spdisplays_mtlgpufamilysupport"]) != "" || g.Vendor == "apple" {
			metal = true
		}
		gpus = append(gpus, g)
	}
	return gpus, metal, nil
}

// parseSizeString parses "4 GB", "1536 MB" and "16 GB" into bytes.
func parseSizeString(s string) uint64 {
	fs := strings.Fields(s)
	if len(fs) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fs[0], 64)
	if err != nil {
		return 0
	}
	unit := uint64(mib)
	if len(fs) > 1 {
		switch strings.ToUpper(fs[1]) {
		case "GB":
			unit = gib
		case "TB":
			unit = gib * 1024
		case "KB":
			unit = 1024
		}
	}
	return uint64(v * float64(unit))
}

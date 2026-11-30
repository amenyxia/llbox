package detect

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	mib = 1 << 20
	gib = 1 << 30
)

// insertEmptyCap adds an empty compute_cap column to the 4-column output of
// the legacy nvidia-smi query so one parser handles both shapes.
func insertEmptyCap(out string) string {
	var b strings.Builder
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimRight(ln, "\r ")
		if ln == "" {
			continue
		}
		if i := strings.LastIndex(ln, ","); i >= 0 {
			ln = ln[:i] + ", [N/A]," + ln[i+1:]
		}
		b.WriteString(ln + "\n")
	}
	return b.String()
}

// parseNvidiaSMI parses `--format=csv,noheader,nounits` rows of
// index,name,memory.total(MiB),compute_cap,driver_version. Fields are taken
// from both ends so a comma inside a GPU name cannot shift the columns.
func parseNvidiaSMI(out string) ([]GPU, error) {
	var gpus []GPU
	var bad []string
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		parts := strings.Split(ln, ",")
		if len(parts) < 5 {
			bad = append(bad, ln)
			continue
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		n := len(parts)
		idx, err := strconv.Atoi(parts[0])
		if err != nil {
			bad = append(bad, ln)
			continue
		}
		g := GPU{
			Index:  idx,
			Vendor: "nvidia",
			Name:   strings.Join(parts[1:n-3], ", "),
			Driver: parts[n-1],
		}
		if mb, err := strconv.ParseUint(parts[n-3], 10, 64); err == nil {
			g.VRAM = mb * mib
		}
		g.CudaArch = capToArch(parts[n-2])
		if g.Driver == "[N/A]" {
			g.Driver = ""
		}
		gpus = append(gpus, g)
	}
	if len(bad) > 0 {
		return gpus, fmt.Errorf("unparseable rows: %q", bad)
	}
	return gpus, nil
}

// capToArch converts "8.9" to "89"; anything else (e.g. "[N/A]") to "".
func capToArch(c string) string {
	maj, min, ok := strings.Cut(strings.TrimSpace(c), ".")
	if !ok {
		return ""
	}
	if _, err := strconv.Atoi(maj); err != nil {
		return ""
	}
	if _, err := strconv.Atoi(min); err != nil {
		return ""
	}
	return maj + min
}

var cardKey = regexp.MustCompile(`^card(\d+)$`)

// parseROCmSMI parses `rocm-smi ... --json`. The tool sometimes prints
// warnings before the JSON, so parsing starts at the first '{'.
func parseROCmSMI(out string) ([]GPU, error) {
	i := strings.Index(out, "{")
	if i < 0 {
		return nil, errors.New("no JSON in output")
	}
	var root map[string]map[string]any
	dec := json.NewDecoder(strings.NewReader(out[i:]))
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("bad JSON: %w", err)
	}
	driver := ""
	if sys, ok := root["system"]; ok {
		driver = anyStr(sys["Driver version"])
	}
	type card struct {
		n int
		g GPU
	}
	var cards []card
	for k, v := range root {
		m := cardKey.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		g := GPU{Index: n, Vendor: "amd", Driver: driver}
		for _, key := range []string{"Card Series", "Card Model", "Card SKU"} {
			if s := anyStr(v[key]); s != "" {
				g.Name = s
				break
			}
		}
		for key, val := range v {
			if strings.HasPrefix(key, "VRAM Total Memory") {
				g.VRAM, _ = strconv.ParseUint(anyStr(val), 10, 64)
			}
		}
		cards = append(cards, card{n, g})
	}
	sort.Slice(cards, func(a, b int) bool { return cards[a].n < cards[b].n })
	gpus := make([]GPU, 0, len(cards))
	for _, c := range cards {
		gpus = append(gpus, c.g)
	}
	return gpus, nil
}

func anyStr(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return ""
}

var sizeKB = regexp.MustCompile(`^Size:\s+(\d+)`)

// parseRocminfo extracts GPU agents from `rocminfo`, used when rocm-smi is
// missing. VRAM is the first GLOBAL pool of the agent (coarse-grained VRAM).
func parseRocminfo(out string) []GPU {
	var gpus []GPU
	var cur *GPU
	isGPU, inGlobal, gotVRAM := false, false, false
	flush := func() {
		if cur != nil && isGPU {
			cur.Index = len(gpus)
			if cur.Name == "" {
				cur.Name = "AMD GPU"
			}
			gpus = append(gpus, *cur)
		}
		cur, isGPU, inGlobal, gotVRAM = nil, false, false, false
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(ln, "Agent "):
			flush()
			cur = &GPU{Vendor: "amd"}
		case cur == nil:
		case strings.HasPrefix(ln, "Marketing Name:"):
			cur.Name = strings.TrimSpace(strings.TrimPrefix(ln, "Marketing Name:"))
		case strings.HasPrefix(ln, "Device Type:"):
			isGPU = strings.Contains(ln, "GPU")
		case strings.HasPrefix(ln, "Segment:"):
			inGlobal = strings.Contains(ln, "GLOBAL")
		case inGlobal && !gotVRAM && sizeKB.MatchString(ln):
			kb, _ := strconv.ParseUint(sizeKB.FindStringSubmatch(ln)[1], 10, 64)
			cur.VRAM, gotVRAM = kb*1024, true
		}
	}
	flush()
	return gpus
}

// parseNvccVersion extracts "12.8" from "Cuda compilation tools, release 12.8, V12.8.93".
var nvccRe = regexp.MustCompile(`release\s+(\d+\.\d+)`)

func parseNvccVersion(out string) string {
	if m := nvccRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

var verRe = regexp.MustCompile(`(\d+)\.(\d+)`)

// parseHipconfig reduces "6.3.42134-a9a80e791" (or "6.3.1-66") to "6.3".
func parseHipconfig(out string) string {
	if m := verRe.FindStringSubmatch(strings.TrimSpace(out)); m != nil {
		return m[1] + "." + m[2]
	}
	return ""
}

var vkInstRe = regexp.MustCompile(`(?m)^Vulkan Instance Version:\s*(\S+)`)

// parseVulkanSummary returns the instance version and the Intel/AMD/NVIDIA/
// Apple physical devices in `vulkaninfo --summary`. Software rasterizers
// (CPU device type, unknown vendor IDs) are dropped.
func parseVulkanSummary(out string) (string, []GPU) {
	ver := ""
	if m := vkInstRe.FindStringSubmatch(out); m != nil {
		ver = m[1]
	}
	var gpus []GPU
	var cur map[string]string
	flush := func() {
		if cur == nil {
			return
		}
		vendor := map[string]string{"0x10de": "nvidia", "0x1002": "amd", "0x8086": "intel", "0x106b": "apple"}[strings.ToLower(cur["vendorID"])]
		if vendor != "" && !strings.Contains(cur["deviceType"], "_CPU") {
			g := GPU{Index: len(gpus), Vendor: vendor, Name: cur["deviceName"], Driver: cur["driverInfo"],
				Unified: strings.Contains(cur["deviceType"], "INTEGRATED")}
			if g.Driver == "" {
				g.Driver = cur["driverVersion"]
			}
			gpus = append(gpus, g)
		}
		cur = nil
	}
	gpuHdr := regexp.MustCompile(`^GPU\d+:`)
	inDevices := false
	for _, ln := range strings.Split(out, "\n") {
		t := strings.TrimSpace(ln)
		if t == "Devices:" {
			inDevices = true
			continue
		}
		if !inDevices {
			continue
		}
		if gpuHdr.MatchString(t) {
			flush()
			cur = map[string]string{}
			continue
		}
		if cur != nil {
			if k, v, ok := strings.Cut(t, "="); ok {
				cur[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	flush()
	return ver, gpus
}

// parseMemInfo returns MemTotal in bytes, or 0.
func parseMemInfo(s string) uint64 {
	for _, ln := range strings.Split(s, "\n") {
		if rest, ok := strings.CutPrefix(ln, "MemTotal:"); ok {
			fs := strings.Fields(rest)
			if len(fs) == 0 {
				return 0
			}
			v, err := strconv.ParseUint(fs[0], 10, 64)
			if err != nil {
				return 0
			}
			if len(fs) > 1 && strings.EqualFold(fs[1], "kB") {
				v *= 1024
			}
			return v
		}
	}
	return 0
}

// cpuFlagMap maps /proc/cpuinfo flag names to the build-relevant names we
// expose; identity entries restrict output to the subset recipes care about.
var cpuFlagMap = map[string]string{
	"sse4_2": "sse4_2", "avx": "avx", "avx2": "avx2", "fma": "fma", "f16c": "f16c",
	"bmi1": "bmi1", "bmi2": "bmi2", "avx_vnni": "avx_vnni",
	"avx512f": "avx512f", "avx512dq": "avx512dq", "avx512cd": "avx512cd",
	"avx512bw": "avx512bw", "avx512vl": "avx512vl", "avx512_vnni": "avx512_vnni",
	"avx512_bf16": "avx512_bf16", "avx512vbmi": "avx512vbmi",
	"amx_tile": "amx_tile", "amx_int8": "amx_int8", "amx_bf16": "amx_bf16",
	// arm64
	"neon": "neon", "asimd": "neon", "fphp": "fp16", "asimdhp": "fp16",
	"asimddp": "dotprod", "sve": "sve", "sve2": "sve2", "i8mm": "i8mm",
	"bf16": "bf16", "sme": "sme",
}

// parseCPUInfo parses Linux /proc/cpuinfo for x86 and arm64 layouts.
func parseCPUInfo(s string) CPU {
	var c CPU
	flags := map[string]bool{}
	physCores := map[string]int{} // physical id → "cpu cores"
	coreIDs := map[string]bool{}  // "phys/core" pairs, fallback for cores
	var phys, core, implementer, part string
	cur := false
	// Simple per-line state machine; per-processor fields reset on "processor".
	var cpuCoresVal string
	endProc := func() {
		if !cur {
			return
		}
		if n, err := strconv.Atoi(cpuCoresVal); err == nil && n > 0 {
			physCores[phys] = n
		}
		if core != "" {
			coreIDs[phys+"/"+core] = true
		}
		phys, core, cpuCoresVal = "", "", ""
		cur = false
	}
	for _, ln := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "processor":
			endProc()
			cur = true
			c.Threads++
		case "model name":
			if c.Model == "" {
				c.Model = v
			}
		case "Hardware", "Model", "cpu model":
			if c.Model == "" {
				c.Model = v
			}
		case "physical id":
			phys = v
		case "core id":
			core = v
		case "cpu cores":
			cpuCoresVal = v
		case "CPU implementer":
			implementer = v
		case "CPU part":
			part = v
		case "flags", "Features":
			for _, f := range strings.Fields(strings.ToLower(v)) {
				if m, ok := cpuFlagMap[f]; ok {
					flags[m] = true
				}
			}
		}
	}
	endProc()
	for _, n := range physCores {
		c.Cores += n
	}
	if c.Cores == 0 && len(coreIDs) > 0 {
		c.Cores = len(coreIDs)
	}
	if c.Cores == 0 {
		c.Cores = c.Threads
	}
	if c.Model == "" && implementer != "" {
		c.Model = fmt.Sprintf("arm64 (implementer %s, part %s)", implementer, part)
	}
	if flags["avx512f"] {
		flags["avx512"] = true // alias used by DESIGN §3.3
	}
	c.Flags = sortedKeys(flags)
	return c
}

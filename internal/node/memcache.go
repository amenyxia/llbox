package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
)

const (
	modelMemPrefix          = "model_mem:"
	modelMemCacheEnabledKey = "cache_model_memory"
	memSampleInterval       = 30 * time.Second
	memSampleDebounce       = 15 * time.Second
)

// ModelMemRecord stores the last observed memory footprint for a loaded model.
type ModelMemRecord struct {
	VRAMBytes int64  `json:"vram_bytes,omitempty"`
	RSSBytes  int64  `json:"rss_bytes,omitempty"`
	CtxSize   string `json:"ctx_size,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ModelMemoryCacheEnabled reports whether persisting measured model memory
// footprints is enabled (defaults to true when unset).
func (n *Node) ModelMemoryCacheEnabled(ctx context.Context) bool {
	if n == nil || n.db == nil {
		return true
	}
	v, err := n.db.Setting(ctx, modelMemCacheEnabledKey)
	if err != nil {
		return true
	}
	v = strings.TrimSpace(strings.ToLower(v))
	return v != "false" && v != "0"
}

// SetModelMemoryCacheEnabled enables or disables persistent caching of
// measured model memory footprints.
func (n *Node) SetModelMemoryCacheEnabled(ctx context.Context, enabled bool) error {
	if n == nil || n.db == nil {
		return nil
	}
	val := "false"
	if enabled {
		val = "true"
	}
	return n.db.SetSetting(ctx, modelMemCacheEnabledKey, val)
}

// ClearModelMemory removes all cached model memory measurements from SQLite.
func (n *Node) ClearModelMemory(ctx context.Context) error {
	if n == nil || n.db == nil {
		return nil
	}
	_, err := n.db.ExecContext(ctx, `DELETE FROM settings WHERE substr(key, 1, 10) = ?`, modelMemPrefix)
	return err
}

// DeleteModelMemory removes a single model's cached memory measurement from SQLite.
func (n *Node) DeleteModelMemory(ctx context.Context, modelID string) error {
	if n == nil || n.db == nil || modelID == "" {
		return nil
	}
	_, err := n.db.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, modelMemPrefix+modelID)
	return err
}

// ModelMemoryStatus returns whether model memory caching is enabled and how
// many cached model entries are currently stored.
func (n *Node) ModelMemoryStatus(ctx context.Context) (bool, int) {
	enabled := n.ModelMemoryCacheEnabled(ctx)
	if n == nil || n.db == nil {
		return enabled, 0
	}
	var count int
	if err := n.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM settings WHERE substr(key, 1, 10) = ?`, modelMemPrefix).Scan(&count); err != nil {
		return enabled, 0
	}
	return enabled, count
}

// RecordModelMemory persists a measured memory footprint for modelID in the
// settings table under "model_mem:<modelID>".
func (n *Node) RecordModelMemory(ctx context.Context, modelID string, rec ModelMemRecord) {
	if n == nil || n.db == nil || modelID == "" || !n.ModelMemoryCacheEnabled(ctx) {
		return
	}
	if rec.UpdatedAt == "" {
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		if n.Log != nil {
			n.Log.Warn("marshal model memory record", "model", modelID, "err", err)
		}
		return
	}
	if err := n.db.SetSetting(ctx, modelMemPrefix+modelID, string(raw)); err != nil && n.Log != nil {
		n.Log.Warn("save model memory record", "model", modelID, "err", err)
	}
}

// AllModelMemory returns all cached model memory footprints keyed by model ID,
// or nil when model memory caching is disabled.
func (n *Node) AllModelMemory(ctx context.Context) map[string]ModelMemRecord {
	if n == nil || n.db == nil || !n.ModelMemoryCacheEnabled(ctx) {
		return nil
	}
	out := map[string]ModelMemRecord{}
	rows, err := n.db.QueryContext(ctx,
		`SELECT key, value FROM settings WHERE substr(key, 1, 10) = ?`, modelMemPrefix)
	if err != nil {
		if n.Log != nil && ctx.Err() == nil {
			n.Log.Warn("load model memory cache", "err", err)
		}
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, val string
		if rows.Scan(&key, &val) != nil {
			continue
		}
		var rec ModelMemRecord
		if json.Unmarshal([]byte(val), &rec) != nil {
			continue
		}
		id := strings.TrimPrefix(key, modelMemPrefix)
		if id != "" {
			out[id] = rec
		}
	}
	return out
}

func (n *Node) apiModelMemory(ctx context.Context) map[string]api.ModelMemoryRecord {
	all := n.AllModelMemory(ctx)
	out := make(map[string]api.ModelMemoryRecord, len(all))
	for id, rec := range all {
		out[id] = api.ModelMemoryRecord{
			VRAMBytes: rec.VRAMBytes,
			RSSBytes:  rec.RSSBytes,
			CtxSize:   rec.CtxSize,
			UpdatedAt: rec.UpdatedAt,
		}
	}
	return out
}

// SampleLoadedModelMemory inspects ready runner instances and persists updated
// VRAM and RSS measurements whenever a loaded model is first observed or its
// footprint changes by more than 1%.
func (n *Node) SampleLoadedModelMemory(ctx context.Context) {
	if !n.ModelMemoryCacheEnabled(ctx) {
		return
	}
	loaded := n.loadedModelInstances()
	if len(loaded) == 0 {
		return
	}
	var tel detect.Telemetry
	if n.telemetry != nil {
		tel = n.telemetry.Sample(ctx)
	}
	n.recordSampledInstances(ctx, loaded, tel)
}

func (n *Node) sampleTelemetry(ctx context.Context) detect.Telemetry {
	tel := n.telemetry.Sample(ctx)
	if len(tel.TopGPU) > 0 {
		tel.TopGPU = n.attributeGPUProcs(ctx, tel.TopGPU)
	}
	if !n.ModelMemoryCacheEnabled(ctx) {
		return tel
	}
	loaded := n.loadedModelInstances()
	if len(loaded) > 0 && n.claimMemSampleWindow(memSampleDebounce) {
		n.recordSampledInstances(ctx, loaded, tel)
	}
	return tel
}

// attributeGPUProcs tags each TopGPU sample with the owning llbox engine
// instance ID by walking each running instance's PID tree. This ensures
// multi-process runners (like vLLM workers) are attributed to their model.
func (n *Node) attributeGPUProcs(ctx context.Context, procs []detect.GPUProc) []detect.GPUProc {
	if n == nil || n.engines == nil || len(procs) == 0 {
		return procs
	}
	insts := n.engines.List()
	if len(insts) == 0 {
		return procs
	}
	var children map[int][]int
	switch runtime.GOOS {
	case "linux":
		children = scanProcChildrenLinux()
	case "windows":
	default:
		children, _ = scanProcPS(ctx)
	}
	pidToInst := map[int]string{}
	for _, x := range insts {
		if x.PID <= 0 || x.State == engine.StateStopped || x.State == engine.StateFailed {
			continue
		}
		for pid := range collectPIDTree(x.PID, children) {
			pidToInst[pid] = x.ID
		}
	}
	if len(pidToInst) == 0 {
		return procs
	}
	out := make([]detect.GPUProc, len(procs))
	copy(out, procs)
	for i := range out {
		if id, ok := pidToInst[out[i].PID]; ok {
			out[i].InstanceID = id
		}
	}
	return out
}

func (n *Node) memSampleLoop(ctx context.Context) {
	t := time.NewTicker(memSampleInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !n.ModelMemoryCacheEnabled(ctx) {
				continue
			}
			loaded := n.loadedModelInstances()
			if len(loaded) == 0 {
				continue
			}
			if !n.claimMemSampleWindow(memSampleDebounce) {
				continue
			}
			var tel detect.Telemetry
			if n.telemetry != nil {
				tel = n.telemetry.Sample(ctx)
			}
			n.recordSampledInstances(ctx, loaded, tel)
		}
	}
}

func (n *Node) claimMemSampleWindow(minGap time.Duration) bool {
	n.memSampleMu.Lock()
	defer n.memSampleMu.Unlock()
	if !n.memSampleAt.IsZero() && time.Since(n.memSampleAt) < minGap {
		return false
	}
	n.memSampleAt = time.Now()
	return true
}

func (n *Node) loadedModelInstances() []engine.Instance {
	if n == nil || n.engines == nil {
		return nil
	}
	var out []engine.Instance
	for _, inst := range n.engines.List() {
		if inst.State == engine.StateReady && !inst.Freed && inst.Model != nil && inst.Model.ID != "" && inst.PID > 0 {
			out = append(out, inst)
		}
	}
	return out
}

func (n *Node) recordSampledInstances(ctx context.Context, loaded []engine.Instance, tel detect.Telemetry) {
	rootPIDs := make([]int, 0, len(loaded))
	for _, inst := range loaded {
		rootPIDs = append(rootPIDs, inst.PID)
	}
	usageByRoot := measureProcessMemory(ctx, rootPIDs, tel)
	cached := n.AllModelMemory(ctx)

	for _, inst := range loaded {
		pm := usageByRoot[inst.PID]
		cur := ModelMemRecord{
			VRAMBytes: pm.vramBytes,
			RSSBytes:  pm.rssBytes,
			CtxSize:   n.effectiveCtxSize(ctx, inst.Model.ID),
		}
		prev, ok := cached[inst.Model.ID]
		// Preserve previously observed VRAM/RSS if the corresponding telemetry
		// source was unavailable during this sample.
		if ok && cur.VRAMBytes == 0 && prev.VRAMBytes > 0 && len(tel.GPUs) == 0 {
			cur.VRAMBytes = prev.VRAMBytes
		}
		if ok && cur.RSSBytes == 0 && prev.RSSBytes > 0 {
			cur.RSSBytes = prev.RSSBytes
		}
		if !shouldUpdateModelMem(prev, ok, cur) {
			continue
		}
		cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		n.RecordModelMemory(ctx, inst.Model.ID, cur)
		cached[inst.Model.ID] = cur
	}
}

func (n *Node) effectiveCtxSize(ctx context.Context, modelID string) string {
	if n == nil || n.loader == nil || modelID == "" {
		return ""
	}
	_, _, eff, err := n.loader.Resolve(ctx, modelID, "", nil)
	if err != nil {
		return ""
	}
	for _, key := range []string{"ctx-size", "c", "max-model-len", "n_ctx"} {
		for _, e := range eff {
			if e.Key == key && e.Value != "" {
				return e.Value
			}
		}
	}
	return ""
}

func shouldUpdateModelMem(prev ModelMemRecord, ok bool, cur ModelMemRecord) bool {
	if cur.VRAMBytes <= 0 && cur.RSSBytes <= 0 {
		return false
	}
	if !ok {
		return true
	}
	if cur.CtxSize != "" && cur.CtxSize != prev.CtxSize {
		return true
	}
	return differsOver1Pct(prev.VRAMBytes, cur.VRAMBytes) || differsOver1Pct(prev.RSSBytes, cur.RSSBytes)
}

func differsOver1Pct(prev, cur int64) bool {
	if prev == cur {
		return false
	}
	if prev <= 0 || cur <= 0 {
		return prev > 0 || cur > 0
	}
	diff := cur - prev
	if diff < 0 {
		diff = -diff
	}
	return diff*100 > prev
}

type procMem struct {
	vramBytes int64
	rssBytes  int64
}

func measureProcessMemory(ctx context.Context, rootPIDs []int, tel detect.Telemetry) map[int]procMem {
	out := make(map[int]procMem, len(rootPIDs))
	if len(rootPIDs) == 0 {
		return out
	}

	var children map[int][]int
	var rssByPID map[int]int64
	switch runtime.GOOS {
	case "linux":
		children = scanProcChildrenLinux()
	case "windows":
		// Windows relies on telemetry TopGPU/TopMemory samples below.
	default:
		children, rssByPID = scanProcPS(ctx)
	}

	// Fallback RSS lookup from telemetry TopMemory if OS scan missed a PID.
	topMemByPID := make(map[int]int64, len(tel.TopMemory))
	for _, p := range tel.TopMemory {
		if p.PID > 0 && p.Bytes > 0 {
			topMemByPID[p.PID] = int64(p.Bytes)
		}
	}

	for _, root := range rootPIDs {
		tree := collectPIDTree(root, children)
		var pm procMem
		for pid := range tree {
			var rss int64
			if runtime.GOOS == "linux" {
				rss, _ = readProcVmRSS(pid)
			} else if rssByPID != nil {
				rss = rssByPID[pid]
			}
			if rss > 0 {
				pm.rssBytes += rss
			} else if fallback := topMemByPID[pid]; fallback > 0 {
				pm.rssBytes += fallback
			}
		}
		for _, gp := range tel.TopGPU {
			if tree[gp.PID] && gp.Bytes > 0 {
				pm.vramBytes += int64(gp.Bytes)
			}
		}
		out[root] = pm
	}
	return out
}

func collectPIDTree(root int, children map[int][]int) map[int]bool {
	tree := map[int]bool{root: true}
	if len(children) == 0 {
		return tree
	}
	queue := []int{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if !tree[ch] {
				tree[ch] = true
				queue = append(queue, ch)
			}
		}
	}
	return tree
}

func scanProcChildrenLinux() map[int][]int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if ppid, ok := readProcPPID(pid); ok && ppid > 0 {
			children[ppid] = append(children[ppid], pid)
		}
	}
	return children
}

func readProcPPID(pid int) (int, bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	s := string(b)
	idx := strings.LastIndexByte(s, ')')
	if idx < 0 || idx+1 >= len(s) {
		return 0, false
	}
	fields := strings.Fields(s[idx+1:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	return ppid, err == nil
}

func readProcVmRSS(pid int) (int64, bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, false
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, false
		}
		return kb * 1024, true
	}
	return 0, false
}

func scanProcPS(ctx context.Context) (map[int][]int, map[int]int64) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(pctx, "ps", "-eo", "pid=,ppid=,rss=").Output()
	if err != nil {
		return nil, nil
	}
	return parseProcPS(string(raw))
}

func parseProcPS(raw string) (map[int][]int, map[int]int64) {
	children := make(map[int][]int)
	rssByPID := make(map[int]int64)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		rssKB, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || pid <= 0 {
			continue
		}
		if ppid > 0 {
			children[ppid] = append(children[ppid], pid)
		}
		if rssKB > 0 {
			rssByPID[pid] = rssKB * 1024
		}
	}
	return children, rssByPID
}

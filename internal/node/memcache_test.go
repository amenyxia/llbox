package node

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/store"
)

func openTestDBForMemCache(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestMemCacheRoundTrip(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mem.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{db: db}

	if got := n.AllModelMemory(ctx); len(got) != 0 {
		t.Fatalf("initial AllModelMemory = %v, want empty", got)
	}

	n.RecordModelMemory(ctx, "qwen-9b", ModelMemRecord{
		VRAMBytes: 6_400_000_000,
		RSSBytes:  1_200_000_000,
		CtxSize:   "8192",
	})
	n.RecordModelMemory(ctx, "llama-3b", ModelMemRecord{
		VRAMBytes: 2_100_000_000,
		RSSBytes:  512_000_000,
		CtxSize:   "4096",
		UpdatedAt: "2026-01-01T00:00:00Z",
	})

	// Reopen DB to verify persistence in SQLite settings table.
	db.Close()
	db2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	n2 := &Node{db: db2}

	got := n2.AllModelMemory(ctx)
	if len(got) != 2 {
		t.Fatalf("len(AllModelMemory) = %d, want 2: %+v", len(got), got)
	}
	q := got["qwen-9b"]
	if q.VRAMBytes != 6_400_000_000 || q.RSSBytes != 1_200_000_000 || q.CtxSize != "8192" || q.UpdatedAt == "" {
		t.Fatalf("qwen-9b = %+v", q)
	}
	l := got["llama-3b"]
	if l.VRAMBytes != 2_100_000_000 || l.RSSBytes != 512_000_000 || l.CtxSize != "4096" || l.UpdatedAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("llama-3b = %+v", l)
	}

	apiMap := n2.apiModelMemory(ctx)
	if apiMap["qwen-9b"].VRAMBytes != q.VRAMBytes || apiMap["qwen-9b"].RSSBytes != q.RSSBytes {
		t.Fatalf("apiModelMemory = %+v", apiMap)
	}
}

func TestMemCacheThresholdAndSampling(t *testing.T) {
	ctx := context.Background()
	db := openTestDBForMemCache(t)
	n := &Node{db: db}

	// First observation with positive VRAM or RSS should write.
	if !shouldUpdateModelMem(ModelMemRecord{}, false, ModelMemRecord{VRAMBytes: 1000, RSSBytes: 500, CtxSize: "4096"}) {
		t.Fatal("expected first observation to trigger update")
	}
	// Zero measurement should never write.
	if shouldUpdateModelMem(ModelMemRecord{}, false, ModelMemRecord{}) {
		t.Fatal("expected zero measurement not to update")
	}
	prev := ModelMemRecord{VRAMBytes: 1000, RSSBytes: 1000, CtxSize: "4096"}
	// <= 1% change should not write.
	if shouldUpdateModelMem(prev, true, ModelMemRecord{VRAMBytes: 1010, RSSBytes: 990, CtxSize: "4096"}) {
		t.Fatal("expected <=1%% change not to trigger update")
	}
	// > 1% VRAM change should write.
	if !shouldUpdateModelMem(prev, true, ModelMemRecord{VRAMBytes: 1011, RSSBytes: 1000, CtxSize: "4096"}) {
		t.Fatal("expected >1%% VRAM change to trigger update")
	}
	// > 1% RSS change should write.
	if !shouldUpdateModelMem(prev, true, ModelMemRecord{VRAMBytes: 1000, RSSBytes: 1011, CtxSize: "4096"}) {
		t.Fatal("expected >1%% RSS change to trigger update")
	}
	// Context size change should write.
	if !shouldUpdateModelMem(prev, true, ModelMemRecord{VRAMBytes: 1000, RSSBytes: 1000, CtxSize: "8192"}) {
		t.Fatal("expected ctx-size change to trigger update")
	}

	// Verify recordSampledInstances records both VRAM and RSS for the current PID.
	pid := os.Getpid()
	tel := detect.Telemetry{
		GPUs: []detect.GPUTelemetry{{Index: 0, Name: "TestGPU", VRAMTotal: 8 << 30}},
		TopGPU: []detect.GPUProc{
			{GPUID: 0, PID: pid, Name: "self", Bytes: 3_500_000_000},
		},
		TopMemory: []detect.ProcSample{
			{PID: pid, Name: "self", Bytes: 128_000_000},
		},
	}
	inst := engine.Instance{
		ID:    "llama/test-model",
		State: engine.StateReady,
		Model: &engine.Model{ID: "test-model"},
		PID:   pid,
	}
	n.recordSampledInstances(ctx, []engine.Instance{inst}, tel)

	got := n.AllModelMemory(ctx)["test-model"]
	if got.VRAMBytes != 3_500_000_000 {
		t.Fatalf("VRAMBytes = %d, want 3500000000", got.VRAMBytes)
	}
	if got.RSSBytes <= 0 {
		t.Fatalf("RSSBytes = %d, want > 0", got.RSSBytes)
	}

	// Debounce window prevents duplicate immediate sampling.
	if !n.claimMemSampleWindow(15 * time.Second) {
		t.Fatal("first debounce claim should succeed")
	}
	if n.claimMemSampleWindow(15 * time.Second) {
		t.Fatal("second immediate debounce claim should be skipped")
	}
}

func TestMemCacheChildPIDTreeAndPSParser(t *testing.T) {
	children, rss := parseProcPS("  100     1 1024\n  101   100 2048\n  102   101 512\n  200     1 4096\n")
	tree := collectPIDTree(100, children)
	if len(tree) != 3 || !tree[100] || !tree[101] || !tree[102] || tree[200] {
		t.Fatalf("unexpected tree: %v", tree)
	}
	var totalRSS int64
	for pid := range tree {
		totalRSS += rss[pid]
	}
	if want := int64((1024 + 2048 + 512) * 1024); totalRSS != want {
		t.Fatalf("totalRSS = %d, want %d", totalRSS, want)
	}
}

func TestMemCacheToggleAndClear(t *testing.T) {
	ctx := context.Background()
	db := openTestDBForMemCache(t)
	n := &Node{db: db}

	// Enabled by default when setting is unset.
	if !n.ModelMemoryCacheEnabled(ctx) {
		t.Fatal("expected cache enabled by default")
	}
	if enabled, count := n.ModelMemoryStatus(ctx); !enabled || count != 0 {
		t.Fatalf("initial status = (%v, %d), want (true, 0)", enabled, count)
	}

	n.RecordModelMemory(ctx, "m1", ModelMemRecord{VRAMBytes: 1000, RSSBytes: 500})
	if enabled, count := n.ModelMemoryStatus(ctx); !enabled || count != 1 {
		t.Fatalf("after record status = (%v, %d), want (true, 1)", enabled, count)
	}

	// Disabling hides cached entries and blocks new recordings.
	if err := n.SetModelMemoryCacheEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if n.ModelMemoryCacheEnabled(ctx) {
		t.Fatal("expected cache disabled after SetModelMemoryCacheEnabled(false)")
	}
	if got := n.AllModelMemory(ctx); got != nil {
		t.Fatalf("AllModelMemory when disabled = %v, want nil", got)
	}
	n.RecordModelMemory(ctx, "m2", ModelMemRecord{VRAMBytes: 2000, RSSBytes: 800})
	if enabled, count := n.ModelMemoryStatus(ctx); enabled || count != 1 {
		t.Fatalf("disabled status = (%v, %d), want (false, 1)", enabled, count)
	}

	// "0" also disables caching.
	if err := db.SetSetting(ctx, modelMemCacheEnabledKey, "0"); err != nil {
		t.Fatal(err)
	}
	if n.ModelMemoryCacheEnabled(ctx) {
		t.Fatal("expected setting '0' to disable cache")
	}

	// Re-enabling exposes existing cached entries again (until cleared), and skips m2 which wasn't recorded.
	if err := n.SetModelMemoryCacheEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	got := n.AllModelMemory(ctx)
	if len(got) != 1 || got["m1"].VRAMBytes != 1000 {
		t.Fatalf("re-enabled AllModelMemory = %+v, want only m1", got)
	}

	// Clearing removes all cached rows without touching the toggle setting.
	if err := n.ClearModelMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if enabled, count := n.ModelMemoryStatus(ctx); !enabled || count != 0 {
		t.Fatalf("after clear status = (%v, %d), want (true, 0)", enabled, count)
	}
	if got := n.AllModelMemory(ctx); len(got) != 0 {
		t.Fatalf("AllModelMemory after clear = %+v, want empty", got)
	}
}


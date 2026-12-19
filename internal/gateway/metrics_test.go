package gateway

import (
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/protocol"
)

func TestMetricsHourBuckets(t *testing.T) {
	now := time.Date(2026, 5, 1, 10, 30, 0, 0, time.UTC)
	m := NewMetrics()
	m.SetClock(func() time.Time { return now })
	ok := protocol.Stats{TokensIn: 5, TokensOut: 7, CachedIn: 2, Duration: 2 * time.Second, TTFT: time.Second, GenPerSec: 40, PromptPerSec: 400}
	m.Record("m", 200, ok)
	m.Record("m", 500, protocol.Stats{Error: "boom", Duration: time.Second})
	m.RecordOn("worker-id", "m", 200, ok)
	if got := m.CloseHours(); len(got) != 0 {
		t.Fatalf("the hour in progress was closed: %+v", got)
	}
	if got := m.Live(); len(got) != 2 {
		t.Fatalf("live = %+v", got)
	}
	now = now.Add(time.Hour)
	got := m.CloseHours()
	if len(got) != 2 || got[0].Computer != "" || got[1].Computer != "worker-id" {
		t.Fatalf("closed = %+v", got)
	}
	b := got[0]
	// PP is weighted by uncached prompt tokens (5 - 2 = 3); TG by output tokens (7).
	if b.Requests != 2 || b.Errors != 1 || b.TokensOut != 7 || b.TokensCach != 2 || b.LatencyN != 1 || b.LatencyMS != 2000 ||
		b.TTFTN != 1 || b.PPN != 3 || b.PPSum != 1200 || b.TGN != 7 || b.TGSum != 280 || b.BusySeconds != 3 {
		t.Fatalf("bucket = %+v", b)
	}
	if again := m.CloseHours(); len(again) != 0 {
		t.Fatalf("an hour closed twice: %+v", again)
	}
	m.Record("m", 200, ok)
	if all := m.TakeAll(); len(all) != 1 {
		t.Fatalf("take all = %+v", all)
	}
}

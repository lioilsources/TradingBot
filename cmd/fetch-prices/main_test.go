package main

import (
	"testing"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
)

func TestPlanBackfill(t *testing.T) {
	insts := []config.Instrument{
		{ID: "USDJPY", Providers: map[string]string{"dukascopy": "USDJPY"}},
		{ID: "USDCNY_FIX", Providers: map[string]string{"chinamoney": "USD/CNY"}},
	}
	now := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	jobs := planBackfill(now, 1, insts)
	if len(jobs) != 13 { // 2025-12-09..2025-12-31, 11 full months, 2026-12-01..08
		t.Fatalf("jobs = %d", len(jobs))
	}
	first, last := jobs[0], jobs[len(jobs)-1]
	if first.DedupKey != "dukascopy_backfill:USDJPY:2025-12" || first.Payload.From != "2025-12-09" || first.Payload.To != "2026-01-01" {
		t.Fatalf("first = %+v", first)
	}
	if last.DedupKey != "dukascopy_backfill:USDJPY:2026-12" || last.Payload.From != "2026-12-01" || last.Payload.To != "2026-12-09" {
		t.Fatalf("last = %+v", last)
	}
	again := planBackfill(now.Add(3*time.Hour), 1, insts)
	if again[5].DedupKey != jobs[5].DedupKey {
		t.Fatal("dedup keys must be stable")
	}
}

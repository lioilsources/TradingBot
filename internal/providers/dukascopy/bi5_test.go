package dukascopy

import (
	"math"
	"os"
	"testing"
	"time"
)

// Fixture: real XPD.CMD/USD hour 2026-12-01 10:00 UTC (407 ticks), checked
// independently with Python's lzma module.
func TestParseFixture(t *testing.T) {
	b, err := os.ReadFile("testdata/XPDCMDUSD_2026-12-01_10h.bi5")
	if err != nil {
		t.Fatal(err)
	}
	h := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ticks, err := ParseBi5(b, h, 0.001)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 407 {
		t.Fatalf("ticks = %d, want 407", len(ticks))
	}
	first := ticks[0]
	if !first.TS.Equal(h.Add(2312*time.Millisecond)) || !near(first.Ask, 892.101) || !near(first.Bid, 889.899) {
		t.Fatalf("first tick = %+v", first)
	}
	bars := Aggregate("XPDUSD", ticks)
	if len(bars) != 57 { // minutes 11, 19 and 20 have no ticks
		t.Fatalf("bars = %d, want 57", len(bars))
	}
	b0 := bars[0]
	if b0.NTicks != 17 || !near(b0.BidO, 889.899) || !near(b0.BidH, 891.649) || !near(b0.BidL, 889.899) ||
		!near(b0.BidC, 890.899) || !near(b0.AskC, 893.101) || !near(b0.MidC, 892.0) || !near(b0.Spread, 2.202) {
		t.Fatalf("bar 0 = %+v", b0)
	}
	if b0.Provider != Provider || b0.Instrument != "XPDUSD" || !b0.TS.Equal(h) {
		t.Fatalf("bar 0 key = %+v", b0)
	}
}

func TestParseEmpty(t *testing.T) {
	ticks, err := ParseBi5(nil, time.Time{}, 0.001)
	if err != nil || len(ticks) != 0 {
		t.Fatalf("empty: %v %v", ticks, err)
	}
}

func TestAggregate(t *testing.T) {
	base := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	ticks := []Tick{
		{TS: base.Add(1 * time.Second), Bid: 10, Ask: 11},
		{TS: base.Add(30 * time.Second), Bid: 12, Ask: 13},
		{TS: base.Add(59 * time.Second), Bid: 9, Ask: 10},
		{TS: base.Add(3*time.Minute + time.Second), Bid: 20, Ask: 20.5},
	}
	bars := Aggregate("X", ticks)
	if len(bars) != 2 {
		t.Fatalf("bars = %d", len(bars))
	}
	a := bars[0]
	if a.BidO != 10 || a.BidH != 12 || a.BidL != 9 || a.BidC != 9 || a.AskH != 13 || a.AskL != 10 ||
		a.MidC != 9.5 || a.Spread != 1 || a.NTicks != 3 {
		t.Fatalf("bar a = %+v", a)
	}
	if !bars[1].TS.Equal(base.Add(3*time.Minute)) || bars[1].NTicks != 1 || bars[1].MidC != 20.25 {
		t.Fatalf("bar b = %+v", bars[1])
	}
}

func TestHourURL(t *testing.T) {
	c := &Client{BaseURL: BaseURL}
	got := c.HourURL("XAUUSD", time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC))
	want := BaseURL + "/XAUUSD/2026/00/02/03h_ticks.bi5"
	if got != want {
		t.Fatalf("url = %s", got)
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

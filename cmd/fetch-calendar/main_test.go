package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/sessions"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fixTimes(t *testing.T) fixingTimes {
	t.Helper()
	vs, err := config.Venues("../../config")
	if err != nil {
		t.Fatal(err)
	}
	return newFixingTimes(vs)
}

func TestDecodeFF(t *testing.T) {
	evs, err := decodeFF(read(t, "ff_thisweek.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 5 {
		t.Fatalf("got %d events", len(evs))
	}
	e := evs[2] // AUD Cash Rate 2026-12-07T22:30:00-05:00
	if e.Name != "Cash Rate" || e.Country != "AU" || e.Currency != "AUD" || e.Importance != "high" {
		t.Errorf("unexpected event %+v", e)
	}
	if want := time.Date(2026, 12, 8, 3, 30, 0, 0, time.UTC); !e.Ts.Equal(want) || e.Ts.Location() != time.UTC {
		t.Errorf("ts %s, want %s", e.Ts, want)
	}
	if e.Forecast == nil || *e.Forecast != "4.85%" {
		t.Errorf("forecast %v", e.Forecast)
	}
	if evs[1].Forecast != nil || evs[1].Previous != nil {
		t.Errorf("empty forecast/previous must be NULL: %+v", evs[1])
	}
	if evs[4].Country != "CN" {
		t.Errorf("CNY -> %s", evs[4].Country)
	}
	if _, err := decodeFF([]byte(`[{"title":"x","country":"USD","date":"bad"}]`)); err == nil {
		t.Error("bad date accepted")
	}
}

func TestDecodeCCPR(t *testing.T) {
	rows, err := decodeCCPR(read(t, "ccpr_his.json"), fixTimes(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows", len(rows))
	}
	r := rows[0]
	if r.Venue != "CFETS" || r.Instrument != "USDCNY_FIX" || r.Slot != "FIX" || r.Value != 6.7062 || r.Currency != "CNY" {
		t.Errorf("unexpected row %+v", r)
	}
	if r.Date.Time.Format("2006-01-02") != "2026-12-08" {
		t.Errorf("date %s", r.Date.Time)
	}
	// 09:15 Shanghai = 01:15 UTC.
	if r.Ts == nil || !r.Ts.Equal(time.Date(2026, 12, 8, 1, 15, 0, 0, time.UTC)) {
		t.Errorf("ts %v", r.Ts)
	}
	if !hasDate(rows, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) || hasDate(rows, time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)) {
		t.Error("hasDate")
	}
	if _, err := decodeCCPR([]byte(`{"head":{"rep_code":"500"}}`), fixTimes(t)); err == nil {
		t.Error("error rep_code accepted")
	}
}

func TestDecodeSGE(t *testing.T) {
	rows, err := decodeSGE(read(t, "sge_benchmark.json"), "2026-12-08", fixTimes(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1].Slot != "PM" || rows[1].Unit != "g" || rows[1].Instrument != "SGE_AU_BENCH" {
		t.Fatalf("unexpected rows %+v", rows)
	}
	// 14:15 Shanghai = 06:15 UTC.
	if !rows[1].Ts.Equal(time.Date(2026, 12, 8, 6, 15, 0, 0, time.UTC)) {
		t.Errorf("ts %v", rows[1].Ts)
	}
}

func TestDecodeLBMA(t *testing.T) {
	rows, err := decodeLBMA(read(t, "lbma_gold_pm.json"), "LBMA_XAU", "PM", 1, fixTimes(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Value != 4225.75 || rows[0].Currency != "USD" {
		t.Fatalf("unexpected rows %+v", rows)
	}
	// 15:00 London in December = 15:00 UTC.
	if !rows[0].Ts.Equal(time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("ts %v", rows[0].Ts)
	}
}

func TestSessionAndHolidayRows(t *testing.T) {
	vs, err := config.Venues("../../config")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := sessionRows(vs)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rows {
		k := r.Venue + "|" + r.Name + "|" + string(rune('0'+r.Dow))
		if seen[k] {
			t.Fatalf("duplicate venue_sessions key %s", k)
		}
		seen[k] = true
	}
	if !seen["SGE|night|5"] || !seen["CFETS|day|1"] {
		t.Error("missing expected session rows")
	}
	rules, err := config.HolidayOverrides("../../config")
	if err != nil {
		t.Fatal(err)
	}
	hs, err := sessions.ExpandRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	hrows, err := holidayRows(hs)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, h := range hrows {
		k := h.Venue + "|" + h.Date.Time.Format("2006-01-02")
		if prev, dup := keys[k]; dup && prev != h.Kind {
			t.Errorf("conflicting holiday kinds for %s: %s vs %s", k, prev, h.Kind)
		}
		keys[k] = h.Kind
	}
	if keys["SGE|2026-02-16"] != "closed" || keys["SHFE|2026-09-30"] != "no_night" {
		t.Error("missing expected holiday rows")
	}
}

func TestDaily(t *testing.T) {
	sha, _ := time.LoadLocation("Asia/Shanghai")
	calls := 0
	d := &daily{name: "x", loc: sha, at: 9*60 + 16, until: 12 * 60, retry: 10 * time.Minute,
		run: func(_ context.Context, day time.Time) (bool, error) { calls++; return calls >= 2, nil }}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	at := func(s string) time.Time {
		v, _ := time.ParseInLocation("2006-01-02 15:04", s, sha)
		return v
	}
	for _, s := range []string{"2026-12-09 09:00", "2026-12-09 09:16", "2026-12-09 09:20", "2026-12-09 09:26", "2026-12-09 09:40", "2026-12-09 12:30"} {
		d.tick(context.Background(), at(s), log)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (09:16 retry at 09:26, then done)", calls)
	}
}

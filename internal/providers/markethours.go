package providers

import (
	"time"
)

// Approximate 24x5 market hours used for coverage and for skipping closed
// hours until F2 brings venue sessions and holidays. The FX week opens on
// Sunday 17:00 New York and closes on Friday 17:00 New York, i.e. 22:00 UTC
// in winter and 21:00 UTC in summer. Spot metals additionally pause daily
// 17:00–18:00 New York (verified on Dukascopy 2026-12: XAUUSD/XPD have no
// ticks then and reopen Sunday 18:00 NY). Holidays are not modelled.

var newYork = mustLoad("America/New_York")

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// Open24x5 reports whether a 24x5 market is open at t.
func Open24x5(t time.Time) bool {
	ny := t.In(newYork)
	switch ny.Weekday() {
	case time.Saturday:
		return false
	case time.Sunday:
		return ny.Hour() >= 17
	case time.Friday:
		return ny.Hour() < 17
	default:
		return true
	}
}

// OpenMetal is Open24x5 minus the daily 17:00–18:00 New York pause.
func OpenMetal(t time.Time) bool { return Open24x5(t) && t.In(newYork).Hour() != 17 }

// MarketOpen applies the rule for an instrument kind (config kind "metal"
// or anything else treated as 24x5 FX).
func MarketOpen(kind string, t time.Time) bool {
	if kind == "metal" {
		return OpenMetal(t)
	}
	return Open24x5(t)
}

// HourOpen reports whether any minute of the UTC hour starting at h is open.
func HourOpen(kind string, h time.Time) bool {
	h = h.UTC().Truncate(time.Hour)
	return MarketOpen(kind, h) || MarketOpen(kind, h.Add(59*time.Minute))
}

// ExpectedMinutes counts open minutes in [from, to).
func ExpectedMinutes(kind string, from, to time.Time) int {
	n := 0
	for m := from.UTC().Truncate(time.Minute); m.Before(to); m = m.Add(time.Minute) {
		if MarketOpen(kind, m) {
			n++
		}
	}
	return n
}

// Coverage is the share of expected minute bars present, given bar counts
// per UTC hour (CountBarsPerHour). Bars in closed minutes are ignored by
// capping each hour at its expected count.
func Coverage(kind string, perHour map[time.Time]int64, from, to time.Time) (got, expected int64) {
	for h := from.UTC().Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
		e := int64(ExpectedMinutes(kind, maxTime(h, from), minTime(h.Add(time.Hour), to)))
		expected += e
		got += min(perHour[h], e)
	}
	return got, expected
}

// HourCoverage counts open hours in [from, to) and those with at least one bar.
func HourCoverage(kind string, perHour map[time.Time]int64, from, to time.Time) (got, expected int64) {
	for h := from.UTC().Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
		if ExpectedMinutes(kind, maxTime(h, from), minTime(h.Add(time.Hour), to)) == 0 {
			continue
		}
		expected++
		if perHour[h] > 0 {
			got++
		}
	}
	return got, expected
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

package providers

import (
	"testing"
	"time"
)

func utc(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func TestOpen24x5(t *testing.T) {
	cases := []struct {
		t    time.Time
		want bool
	}{
		{utc(2026, 12, 5, 12, 0), false},  // Saturday
		{utc(2026, 12, 6, 21, 59), false}, // Sunday before open (winter, 17:00 NY = 22:00 UTC)
		{utc(2026, 12, 6, 22, 0), true},   // Sunday open
		{utc(2026, 12, 9, 3, 0), true},    // Wednesday
		{utc(2026, 12, 11, 21, 59), true}, // Friday last minute
		{utc(2026, 12, 11, 22, 0), false}, // Friday close
		{utc(2026, 7, 5, 21, 0), true},    // Sunday open in summer (21:00 UTC)
		{utc(2026, 7, 10, 21, 0), false},  // Friday close in summer
	}
	for _, c := range cases {
		if got := Open24x5(c.t); got != c.want {
			t.Errorf("Open24x5(%s) = %v, want %v", c.t, got, c.want)
		}
	}
}

func TestOpenMetal(t *testing.T) {
	if OpenMetal(utc(2026, 12, 8, 22, 30)) || !OpenMetal(utc(2026, 12, 8, 23, 0)) || !OpenMetal(utc(2026, 12, 8, 21, 59)) {
		t.Fatal("metal daily pause 22:00-23:00 UTC in winter")
	}
	if OpenMetal(utc(2026, 7, 7, 21, 30)) || !OpenMetal(utc(2026, 7, 7, 22, 0)) {
		t.Fatal("metal daily pause 21:00-22:00 UTC in summer")
	}
}

func TestExpectedAndCoverage(t *testing.T) {
	from, to := utc(2026, 12, 5, 0, 0), utc(2026, 12, 12, 0, 0) // Sat..Sat
	if n := ExpectedMinutes("fx", from, to); n != 5*1440 {
		t.Fatalf("expected minutes = %d", n)
	}
	if n := ExpectedMinutes("metal", from, to); n != 5*1440-5*60 {
		t.Fatalf("metal expected minutes = %d", n)
	}
	if HourOpen("fx", utc(2026, 12, 6, 21, 0)) || !HourOpen("fx", utc(2026, 12, 6, 22, 0)) || HourOpen("metal", utc(2026, 12, 6, 22, 0)) {
		t.Fatal("HourOpen around Sunday open")
	}
	per := map[time.Time]int64{
		utc(2026, 12, 6, 22, 0): 60,
		utc(2026, 12, 6, 23, 0): 30,
		utc(2026, 12, 5, 10, 0): 60, // Saturday bars are ignored
	}
	got, exp := Coverage("fx", per, utc(2026, 12, 6, 20, 0), utc(2026, 12, 7, 0, 0))
	if got != 90 || exp != 120 {
		t.Fatalf("coverage = %d/%d", got, exp)
	}
	hg, he := HourCoverage("fx", per, utc(2026, 12, 6, 20, 0), utc(2026, 12, 7, 1, 0))
	if hg != 2 || he != 3 {
		t.Fatalf("hour coverage = %d/%d", hg, he)
	}
}

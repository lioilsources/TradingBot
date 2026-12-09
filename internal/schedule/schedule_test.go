package schedule

import (
	"testing"
	"time"
)

func keys(now time.Time) map[string]string {
	m := map[string]string{}
	for _, j := range Due(now) {
		m[j.Kind] = j.DedupKey
	}
	return m
}

func TestDueKeysStableWithinPeriod(t *testing.T) {
	a := keys(time.Date(2026, 12, 9, 10, 1, 0, 0, time.UTC))
	b := keys(time.Date(2026, 12, 9, 10, 4, 59, 0, time.UTC))
	c := keys(time.Date(2026, 12, 9, 10, 5, 0, 0, time.UTC))
	if a["score_sentiment"] != b["score_sentiment"] || a["score_sentiment"] == c["score_sentiment"] {
		t.Fatalf("sentiment keys: %v %v %v", a, b, c)
	}
	if a["train_base_price"] != c["train_base_price"] {
		t.Fatal("weekly key changed within week")
	}
	if a["holidays_refresh"] != "holidays_refresh:2026" {
		t.Fatalf("holidays key %q", a["holidays_refresh"])
	}
}

func TestWeekStart(t *testing.T) {
	// Sunday 2026-12-13 02:59 belongs to the previous week (starts 2026-12-06 03:00).
	got := weekStart(time.Date(2026, 12, 13, 2, 59, 0, 0, time.UTC))
	if want := time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("got %s want %s", got, want)
	}
	got = weekStart(time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC))
	if want := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestNoHolidayJobOutsideDecember(t *testing.T) {
	if _, ok := keys(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))["holidays_refresh"]; ok {
		t.Fatal("unexpected holidays job")
	}
}

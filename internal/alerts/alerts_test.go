package alerts

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func TestEvaluate(t *testing.T) {
	old := t0.Add(-11 * time.Minute)
	fresh := t0.Add(-time.Minute)
	got := Evaluate(Inputs{
		Now: t0, StartedAt: t0.Add(-time.Hour),
		Heartbeats:    []Heartbeat{{"nb", old}, {"spark", fresh}},
		ExpectedHosts: []string{"nb", "spark", "ghost"},
		Feeds:         []Feed{{"fed", 60, &old}, {"boj", 60, &fresh}, {"new", 60, nil}},
		OldestQueued:  &old,
		Prices:        []Price{{"XAUUSD", "goldapi", old, true}, {"USDJPY", "oanda", old, false}},
	})
	want := []string{"feed:fed", "feed:new", "heartbeat:ghost", "heartbeat:nb", "price:XAUUSD:goldapi", "queue"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].Key != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}

func TestNotifierRepeatAndRecovery(t *testing.T) {
	n := &Notifier{Repeat: 2 * time.Hour}
	a := []Alert{{"heartbeat:nb", "x"}}
	if m := n.Filter(t0, a); len(m) != 1 {
		t.Fatal(m)
	}
	if m := n.Filter(t0.Add(time.Hour), a); len(m) != 0 {
		t.Fatal(m)
	}
	if m := n.Filter(t0.Add(2*time.Hour), a); len(m) != 1 {
		t.Fatal(m)
	}
	if m := n.Filter(t0.Add(3*time.Hour), nil); len(m) != 1 || m[0] != "✅ OK: heartbeat:nb" {
		t.Fatal(m)
	}
}

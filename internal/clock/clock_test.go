package clock

import (
	"context"
	"testing"
	"time"
)

func TestManualSleepWakesOnAdvance(t *testing.T) {
	start := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	m := NewManual(start, Replay)
	done := make(chan error, 1)
	go func() { done <- m.Sleep(context.Background(), 10*time.Minute) }()
	// Give the goroutine a chance to register; Set is safe either way
	// because a waiter registered after Set computes from the new now.
	for i := 0; i < 100; i++ {
		m.mu.Lock()
		n := len(m.waiters)
		m.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := m.Advance(5 * time.Minute); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("woke too early")
	default:
	}
	if err := m.Advance(5 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestManualRejectsBackwards(t *testing.T) {
	start := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	m := NewManual(start, Sim)
	if err := m.Set(start.Add(-time.Second)); err == nil {
		t.Fatal("expected error")
	}
}

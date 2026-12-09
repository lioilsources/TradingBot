// Package clock is the only place allowed to read wall time (plan ch. 3).
// Pipeline code takes a Clock; live uses the system clock, replay and sim use
// a Manual clock that a driver advances event by event.
package clock

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Mode is the clock mode recorded in runs.kind.
type Mode string

const (
	Live   Mode = "live"
	Replay Mode = "replay"
	Sim    Mode = "sim"
)

// Clock is the time source for all pipeline code.
type Clock interface {
	Now() time.Time
	// Sleep waits d of clock time or until ctx is done.
	Sleep(ctx context.Context, d time.Duration) error
	Mode() Mode
}

// System is the live clock. Times are always UTC.
type System struct{}

func (System) Now() time.Time { return time.Now().UTC() }
func (System) Mode() Mode     { return Live }
func (System) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Manual is a clock that only moves when Set or Advance is called.
// Sleepers wake once the clock passes their deadline.
type Manual struct {
	mu      sync.Mutex
	now     time.Time
	mode    Mode
	waiters []waiter
}

type waiter struct {
	until time.Time
	ch    chan struct{}
}

// NewManual returns a manual clock in replay or sim mode.
func NewManual(start time.Time, mode Mode) *Manual {
	if mode == Live {
		panic("clock: manual clock cannot be live")
	}
	return &Manual{now: start.UTC(), mode: mode}
}

func (m *Manual) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

func (m *Manual) Mode() Mode { return m.mode }

// Set moves the clock to t. Moving backwards is an error.
func (m *Manual) Set(t time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t = t.UTC()
	if t.Before(m.now) {
		return fmt.Errorf("clock: cannot move back from %s to %s", m.now, t)
	}
	m.now = t
	kept := m.waiters[:0]
	for _, w := range m.waiters {
		if !w.until.After(t) {
			close(w.ch)
		} else {
			kept = append(kept, w)
		}
	}
	m.waiters = kept
	return nil
}

// Advance moves the clock forward by d.
func (m *Manual) Advance(d time.Duration) error { return m.Set(m.Now().Add(d)) }

func (m *Manual) Sleep(ctx context.Context, d time.Duration) error {
	m.mu.Lock()
	w := waiter{until: m.now.Add(d), ch: make(chan struct{})}
	if d <= 0 {
		m.mu.Unlock()
		return nil
	}
	m.waiters = append(m.waiters, w)
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.ch:
		return nil
	}
}

// FromEnv returns the clock for a process. Only live is supported from the
// environment; replay and sim clocks are created by their drivers.
func FromEnv(mode string) (Clock, error) {
	switch Mode(mode) {
	case "", Live:
		return System{}, nil
	default:
		return nil, fmt.Errorf("clock: mode %q must be created by its driver", mode)
	}
}

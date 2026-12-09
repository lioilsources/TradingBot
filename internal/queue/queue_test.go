package queue

import (
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	cases := map[int32]time.Duration{0: time.Minute, 1: time.Minute, 2: 2 * time.Minute, 4: 8 * time.Minute, 7: time.Hour, 40: time.Hour}
	for a, want := range cases {
		if got := Backoff(a); got != want {
			t.Errorf("Backoff(%d) = %s, want %s", a, got, want)
		}
	}
}

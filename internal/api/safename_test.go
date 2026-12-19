package api

import "testing"

func TestSafeName(t *testing.T) {
	for _, s := range []string{"BASE_PRICE", "2026-12-19+abc123def456", "live", "run.1"} {
		if !safeName.MatchString(s) {
			t.Errorf("%q rejected", s)
		}
	}
	for _, s := range []string{"", "..", ".hidden", "../x", "a/b", "a b", "x;rm"} {
		if safeName.MatchString(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

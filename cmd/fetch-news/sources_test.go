package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lioilsources/TradingBot/internal/config"
)

// TestSourcesYAML checks config/sources.yaml against plan ch. 5.1.
func TestSourcesYAML(t *testing.T) {
	sf, err := config.Sources("../../config")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	enabledAB := 0
	for _, s := range sf.Sources {
		if names[s.Name] {
			t.Errorf("duplicate source %s", s.Name)
		}
		names[s.Name] = true
		if s.Name == "" || s.URL == "" || s.Kind == "" || s.Country == "" || s.City == "" || s.TZ == "" || s.Lang == "" || s.LicenseNote == "" {
			t.Errorf("%s: missing field", s.Name)
		}
		switch s.FetchKind {
		case "rss":
			if s.Verified == "" {
				t.Errorf("%s: rss source without verified date", s.Name)
			}
		case "akshare":
			if !strings.HasPrefix(s.URL, "akshare:") {
				t.Errorf("%s: akshare url must start with akshare:", s.Name)
			}
		default:
			t.Errorf("%s: fetch_kind %q", s.Name, s.FetchKind)
		}
		lo, hi := 30, 120
		if s.Tier == "A" {
			hi = 60
		} else if s.Tier != "B" {
			t.Errorf("%s: tier %s", s.Name, s.Tier)
		}
		if s.PollIntervalS < lo || s.PollIntervalS > hi {
			t.Errorf("%s: poll_interval_s %d outside %d–%d", s.Name, s.PollIntervalS, lo, hi)
		}
		if s.IsEnabled() {
			enabledAB++
		}
	}
	if enabledAB < 40 {
		t.Errorf("only %d enabled A/B sources, plan wants ≥ 40", enabledAB)
	}
	langs := map[string]int{}
	for _, q := range sf.Gdelt {
		langs[q.Lang]++
		if q.Name == "" || !strings.Contains(q.Query, "sourcelang:") {
			t.Errorf("gdelt %q: needs name and sourcelang filter", q.Name)
		}
		for _, term := range gdeltTerms(q.Query) {
			if utf8.RuneCountInString(term) < 3 {
				t.Errorf("gdelt %s: keyword %q shorter than 3 characters (GDELT rejects it)", q.Name, term)
			}
		}
	}
	if len(sf.Gdelt) != 18 || langs["en"] != 6 || langs["ja"] != 6 || langs["zh"] != 6 {
		t.Errorf("gdelt queries: %d %v, want 6 topics × en/ja/zh", len(sf.Gdelt), langs)
	}
}

// gdeltTerms splits a query into keywords and quoted phrases (operators dropped).
func gdeltTerms(q string) []string {
	var out []string
	for i, part := range strings.Split(q, `"`) {
		if i%2 == 1 {
			out = append(out, part) // quoted phrase
			continue
		}
		for _, f := range strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(part)) {
			if f != "OR" && !strings.Contains(f, ":") {
				out = append(out, f)
			}
		}
	}
	return out
}

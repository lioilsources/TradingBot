package feeds

import (
	"testing"
	"time"
)

func TestNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"HTTPS://WWW.Example.com:443/a/b?utm_source=x&id=2&UTM_medium=y&b=1#frag": "https://www.example.com/a/b?b=1&id=2",
		"http://example.com:80":                    "http://example.com/",
		"https://example.com/x?fbclid=abc":         "https://example.com/x",
		"https://example.com:8443/x?z=1&a=2":       "https://example.com:8443/x?a=2&z=1",
		" https://ex.com/p?ref=rss&gclid=1&q=a b ": "https://ex.com/p?q=a+b",
	}
	for in, want := range cases {
		got, err := NormalizeURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/relative", "example.com/x"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) want error", bad)
		}
	}
	a, _ := NormalizeURL("https://ex.com/a?utm_campaign=1")
	b, _ := NormalizeURL("https://EX.com/a#top")
	if Hash(a) != Hash(b) || len(Hash(a)) != 64 {
		t.Errorf("hash mismatch for equivalent URLs")
	}
}

func TestPrecision(t *testing.T) {
	seen := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { t := seen.Add(d); return &t }
	cases := []struct {
		name string
		pub  *time.Time
		raw  string
		want string
	}{
		{"missing", nil, "", PrecUnknown},
		{"future", at(10 * time.Minute), "Wed, 09 Dec 2026 12:10:00 GMT", PrecUnknown},
		{"skew ok", at(30 * time.Second), "Wed, 09 Dec 2026 12:00:30 GMT", PrecSecond},
		{"too old", at(-25 * time.Hour), "Tue, 08 Dec 2026 11:00:00 GMT", PrecUnknown},
		{"seconds", at(-5 * time.Minute), "Wed, 09 Dec 2026 11:55:00 GMT", PrecSecond},
		{"minutes", at(-5 * time.Minute), "2026-12-09T11:55Z", PrecMinute},
		{"date", at(-12 * time.Hour), "2026-12-09", PrecDate},
	}
	for _, c := range cases {
		if got := Precision(c.pub, c.raw, seen); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
	if EffectiveTime(at(-time.Hour), PrecUnknown, seen) != seen {
		t.Error("unknown precision must use first_seen_at")
	}
}

func TestContamination(t *testing.T) {
	c := NewContamination(time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC))
	if !c.Is(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)) || c.Is(time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)) {
		t.Error("cutoff + 30 days boundary")
	}
	if (Contamination{}).Is(time.Time{}) {
		t.Error("unset cutoff must not contaminate")
	}
}

func TestDetectLang(t *testing.T) {
	cases := []struct{ text, fb, want string }{
		{"日銀、追加利上げを決定", "en", "ja"},
		{"人民银行下调存款准备金率", "en", "zh"},
		{"日本銀行総裁会見", "ja", "ja"},
		{"한국은행 기준금리 동결", "en", "ko"},
		{"Fed holds rates steady", "en", "en"},
		{"BOJ raises rates to 1%", "ja", "en"},
		{"", "zh", "zh"},
	}
	for _, c := range cases {
		if got := DetectLang(c.text, c.fb); got != c.want {
			t.Errorf("DetectLang(%q,%s) = %s want %s", c.text, c.fb, got, c.want)
		}
	}
}

func TestStripHTML(t *testing.T) {
	got := StripHTML(`<p>Gold <b>rises</b>&amp; falls</p><script>x()</script>`)
	if got != "Gold rises & falls" {
		t.Errorf("got %q", got)
	}
}

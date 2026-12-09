package rss

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

func parseFixture(t *testing.T, name string, src db.Source, now time.Time) []db.InsertArticleParams {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := Parse(b, src, now, feeds.Contamination{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("%s: got %d items, want 3", name, len(rows))
	}
	for _, r := range rows {
		if r.SourceID != src.ID || r.FirstSeenAt != now || r.UrlHash != feeds.Hash(r.Url) || r.Status != "new" || r.FetchMethod != "rss" || r.Title == "" {
			t.Errorf("%s: bad row %+v", name, r)
		}
	}
	return rows
}

func TestParseRSS(t *testing.T) {
	src := db.Source{ID: 7, Lang: "en"}
	now := time.Date(2026, 11, 24, 19, 3, 0, 0, time.UTC)
	rows := parseFixture(t, "fed_monetary.rss.xml", src, now)
	r := rows[0]
	if r.Url != "https://www.federalreserve.gov/newsevents/pressreleases/monetary20261124a.htm" {
		t.Errorf("url %s", r.Url)
	}
	if r.Title != "Minutes of the Board's discount rate meetings on October 19 and October 28, 2026" {
		t.Errorf("title %q", r.Title)
	}
	if r.PublishedAt == nil || !r.PublishedAt.Equal(time.Date(2026, 11, 24, 19, 0, 0, 0, time.UTC)) || r.PublishedPrecision != feeds.PrecSecond {
		t.Errorf("published %v %s", r.PublishedAt, r.PublishedPrecision)
	}
	if rows[1].PublishedPrecision != feeds.PrecUnknown { // a week older than first sight
		t.Errorf("old item precision %s", rows[1].PublishedPrecision)
	}
}

func TestParseAtom(t *testing.T) {
	src := db.Source{ID: 3, Lang: "en"}
	now := time.Date(2026, 12, 8, 23, 1, 0, 0, time.UTC)
	rows := parseFixture(t, "jiji_en.atom.xml", src, now)
	r := rows[0]
	if r.Url != "https://jen.jiji.com/bw-news/20261208451373/" || r.Lang != "en" {
		t.Errorf("url %s lang %s", r.Url, r.Lang)
	}
	if r.PublishedAt == nil || !r.PublishedAt.Equal(time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)) || r.PublishedPrecision != feeds.PrecSecond {
		t.Errorf("published %v %s", r.PublishedAt, r.PublishedPrecision)
	}
	if r.Lead == "" || len([]rune(r.Lead)) > 1000 {
		t.Errorf("lead %d runes", len([]rune(r.Lead)))
	}
}

func TestParseJapanese(t *testing.T) {
	src := db.Source{ID: 9, Lang: "ja"}
	now := time.Date(2026, 12, 8, 22, 30, 0, 0, time.UTC)
	rows := parseFixture(t, "nhk_economy_ja.rss.xml", src, now)
	r := rows[0]
	if r.Title != "EVやHVで使用の電池 国内リサイクル体制を2035年までに構築へ" || r.Lang != "ja" {
		t.Errorf("title %q lang %s", r.Title, r.Lang)
	}
	// 07:08:10 +0900 = 22:08:10 UTC
	if r.PublishedAt == nil || !r.PublishedAt.Equal(time.Date(2026, 12, 8, 22, 8, 10, 0, time.UTC)) || r.PublishedPrecision != feeds.PrecSecond {
		t.Errorf("published %v %s", r.PublishedAt, r.PublishedPrecision)
	}
	if r.PublishedAt.Location() != time.UTC {
		t.Error("published_at must be UTC")
	}
}

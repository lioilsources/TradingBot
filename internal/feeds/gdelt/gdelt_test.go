package gdelt

import (
	"net/url"
	"os"
	"testing"
	"time"
)

func TestDecodeFixture(t *testing.T) {
	b, err := os.ReadFile("testdata/artlist.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Articles) != 3 {
		t.Fatalf("got %d articles", len(r.Articles))
	}
	a := r.Articles[0]
	if a.Domain != "straitstimes.com" || a.Language != "English" || a.SourceCountry != "Singapore" || a.Title == "" {
		t.Errorf("article %+v", a)
	}
	seen, err := SeenDate(a.SeenDate)
	if err != nil || !seen.Equal(time.Date(2026, 12, 8, 17, 15, 0, 0, time.UTC)) {
		t.Errorf("seendate %v %v", seen, err)
	}
	if LangCode(a.Language) != "en" || CountryCode(r.Articles[2].SourceCountry) != "US" {
		t.Error("code mapping")
	}
}

func TestDecodeEmpty(t *testing.T) {
	r, err := Decode([]byte("{}"))
	if err != nil || len(r.Articles) != 0 {
		t.Errorf("empty: %v %v", r, err)
	}
}

func TestQueryURL(t *testing.T) {
	s := time.Date(2026, 12, 9, 11, 30, 0, 0, time.UTC)
	u, err := url.Parse(QueryURL("(yen OR 円安) sourcelang:japanese", s, s.Add(30*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("query") != "(yen OR 円安) sourcelang:japanese" || q.Get("startdatetime") != "20261209113000" ||
		q.Get("enddatetime") != "20261209120000" || q.Get("mode") != "ArtList" || q.Get("format") != "json" || q.Get("maxrecords") != "250" {
		t.Errorf("query %v", q)
	}
}

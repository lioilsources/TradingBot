package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/store/db"
)

// ffURL verified 2026-12-09: HTTP 200 application/json, fields
// title,country,date,impact,forecast,previous (no actual). "country" holds a
// currency code; dates carry the New York offset. The host rate-limits, so we
// poll hourly with conditional headers and back off on 429.
const ffURL = "https://nfs.faireconomy.media/ff_calendar_thisweek.json"

type ffEvent struct {
	Title    string `json:"title"`
	Country  string `json:"country"`
	Date     string `json:"date"`
	Impact   string `json:"impact"`
	Forecast string `json:"forecast"`
	Previous string `json:"previous"`
}

type ffState struct {
	next     time.Time
	etag     string
	modified string
	last     [32]byte
}

// currencyCountry maps ForexFactory currency codes to ISO country codes.
var currencyCountry = map[string]string{
	"USD": "US", "EUR": "EU", "GBP": "GB", "JPY": "JP", "CNY": "CN", "AUD": "AU",
	"NZD": "NZ", "CAD": "CA", "CHF": "CH", "ALL": "ALL",
}

func decodeFF(b []byte) ([]db.UpsertEconEventParams, error) {
	var evs []ffEvent
	if err := json.Unmarshal(b, &evs); err != nil {
		return nil, fmt.Errorf("decode ff: %w", err)
	}
	out := make([]db.UpsertEconEventParams, 0, len(evs))
	for _, e := range evs {
		ts, err := time.Parse(time.RFC3339, e.Date)
		if err != nil {
			return nil, fmt.Errorf("ff %q date %q: %w", e.Title, e.Date, err)
		}
		cur := strings.ToUpper(strings.TrimSpace(e.Country))
		country, ok := currencyCountry[cur]
		if !ok {
			country = cur
		}
		out = append(out, db.UpsertEconEventParams{
			Ts: ts.UTC(), Country: country, Currency: cur, Name: strings.TrimSpace(e.Title),
			Importance: strings.ToLower(e.Impact), Forecast: optional(e.Forecast), Previous: optional(e.Previous),
		})
	}
	return out, nil
}

func optional(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

// pollFF fetches the weekly calendar at most hourly. An event moved by
// ForexFactory leaves its old row behind (unique key includes ts).
func (s *svc) pollFF(ctx context.Context, now time.Time) {
	if now.Before(s.ff.next) {
		return
	}
	s.ff.next = now.Add(time.Hour)
	hdr := http.Header{}
	if s.ff.etag != "" {
		hdr.Set("If-None-Match", s.ff.etag)
	}
	if s.ff.modified != "" {
		hdr.Set("If-Modified-Since", s.ff.modified)
	}
	resp, b, err := s.get(ctx, http.MethodGet, ffURL, hdr)
	if err != nil {
		s.log.Error("ff fetch", "err", err)
		return
	}
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return
	case resp.StatusCode == http.StatusTooManyRequests:
		s.ff.next = now.Add(3 * time.Hour)
		s.log.Warn("ff rate limited, backing off", "until", s.ff.next)
		return
	case resp.StatusCode != http.StatusOK:
		s.log.Error("ff fetch", "status", resp.StatusCode)
		return
	}
	s.ff.etag, s.ff.modified = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	if h := hash(b); h == s.ff.last {
		return
	} else {
		s.ff.last = h
	}
	evs, err := decodeFF(b)
	if err != nil {
		s.log.Error("ff decode", "err", err)
		return
	}
	n := 0
	for _, e := range evs {
		if err := s.st.Q.UpsertEconEvent(ctx, e); err != nil {
			s.log.Error("ff upsert", "event", e.Name, "err", err)
			continue
		}
		n++
	}
	s.log.Info("ff calendar", "events", len(evs), "upserted", n)
}

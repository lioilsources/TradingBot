// Package gdelt queries the GDELT DOC 2.0 API (ArtList, JSON) for discovery.
// GDELT lags originals by 15–30 min, so its rows feed source discovery,
// cluster timelines and backfill, never speed (plan ch. 5.1 tier C).
package gdelt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

const (
	Endpoint = "https://api.gdeltproject.org/api/v2/doc/doc"
	// Interval matches GDELT's 15-minute update cycle.
	Interval = 15 * time.Minute
	// MinGap is the documented ≥ 5 s between requests; we keep a margin.
	MinGap = 6 * time.Second
	// window overlaps the previous cycle; url_hash dedupes the overlap.
	window   = 30 * time.Minute
	seenFmt  = "20060102T150405Z"
	queryFmt = "20060102150405"
)

// ErrRateLimited is returned on HTTP 429 (GDELT answers with a plain-text notice).
var ErrRateLimited = errors.New("gdelt: rate limited")

// Article is one element of the ArtList "articles" array.
type Article struct {
	URL           string `json:"url"`
	URLMobile     string `json:"url_mobile"`
	Title         string `json:"title"`
	SeenDate      string `json:"seendate"` // 20261208T231500Z, UTC
	SocialImage   string `json:"socialimage"`
	Domain        string `json:"domain"`
	Language      string `json:"language"`      // English name, e.g. "Japanese"
	SourceCountry string `json:"sourcecountry"` // English name, e.g. "Japan"
}

// Response is the ArtList JSON body; an empty result is "{}".
type Response struct {
	Articles []Article `json:"articles"`
}

// Decode parses an ArtList JSON body.
func Decode(b []byte) (Response, error) {
	var r Response
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("decode gdelt json: %w", err)
	}
	return r, nil
}

// SeenDate parses the seendate field.
func SeenDate(s string) (time.Time, error) { return time.Parse(seenFmt, s) }

// QueryURL builds an ArtList request for [start, end).
func QueryURL(q string, start, end time.Time) string {
	v := url.Values{}
	v.Set("query", q)
	v.Set("mode", "ArtList")
	v.Set("format", "json")
	v.Set("maxrecords", "250")
	v.Set("sort", "DateAsc")
	v.Set("startdatetime", start.UTC().Format(queryFmt))
	v.Set("enddatetime", end.UTC().Format(queryFmt))
	return Endpoint + "?" + v.Encode()
}

// SourceStore adds discovered-source creation to feeds.Store.
type SourceStore interface {
	feeds.Store
	EnsureDiscoveredSource(ctx context.Context, arg db.EnsureDiscoveredSourceParams) (int64, error)
}

// Client runs the topic queries every Interval.
type Client struct {
	Queries []config.GdeltQuery
	Store   SourceStore
	Clock   clock.Clock
	HTTP    *http.Client
	UA      string
	Contam  feeds.Contamination
	Log     *slog.Logger

	mu      sync.Mutex
	last    time.Time
	sources map[string]int64 // domain → source id
}

// Run loops until ctx is done.
func (c *Client) Run(ctx context.Context) error {
	for {
		start := c.Clock.Now()
		for _, q := range c.Queries {
			n, err := c.RunQuery(ctx, q, start.Add(-window), start)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				c.Log.Warn("gdelt query failed", "query", q.Name, "err", err)
				if errors.Is(err, ErrRateLimited) {
					if err := c.Clock.Sleep(ctx, time.Minute); err != nil {
						return err
					}
				}
				continue
			}
			c.Log.Debug("gdelt query", "query", q.Name, "new", n)
		}
		if err := c.Clock.Sleep(ctx, start.Add(Interval).Sub(c.Clock.Now())); err != nil {
			return err
		}
	}
}

// RunQuery fetches one query window and stores new articles.
func (c *Client) RunQuery(ctx context.Context, q config.GdeltQuery, start, end time.Time) (int, error) {
	if err := c.throttle(ctx); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, QueryURL(q.Query, start, end), nil)
	if err != nil {
		return 0, fmt.Errorf("request: %w", err)
	}
	req.Header.Set("User-Agent", c.UA)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("get: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return 0, fmt.Errorf("read: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return 0, ErrRateLimited
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("http %d: %s", resp.StatusCode, feeds.Truncate(string(b), 200))
	}
	// Query errors (e.g. "keyword that was too short") come as HTTP 200 plain text.
	if t := strings.TrimSpace(string(b)); !strings.HasPrefix(t, "{") {
		return 0, fmt.Errorf("gdelt %s: %s", q.Name, feeds.Truncate(t, 200))
	}
	r, err := Decode(b)
	if err != nil {
		return 0, err
	}
	now := c.Clock.Now()
	n := 0
	for _, a := range r.Articles {
		row, ok := c.row(ctx, a, now)
		if !ok {
			continue
		}
		isNew, err := feeds.Insert(ctx, c.Store, row)
		if err != nil {
			return n, err
		}
		if isNew {
			n++
		}
	}
	return n, nil
}

// throttle enforces MinGap between requests across all queries.
func (c *Client) throttle(ctx context.Context) error {
	c.mu.Lock()
	wait := c.last.Add(MinGap).Sub(c.Clock.Now())
	c.mu.Unlock()
	if wait > 0 {
		if err := c.Clock.Sleep(ctx, wait); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.last = c.Clock.Now()
	c.mu.Unlock()
	return nil
}

func (c *Client) row(ctx context.Context, a Article, now time.Time) (db.InsertArticleParams, bool) {
	norm, err := feeds.NormalizeURL(a.URL)
	if err != nil || strings.TrimSpace(a.Title) == "" {
		return db.InsertArticleParams{}, false
	}
	src, err := c.source(ctx, a, norm)
	if err != nil {
		c.Log.Warn("gdelt source", "domain", a.Domain, "err", err)
		return db.InsertArticleParams{}, false
	}
	var seen *time.Time
	if t, err := SeenDate(a.SeenDate); err == nil {
		seen = &t
	}
	lang := LangCode(a.Language)
	return db.InsertArticleParams{
		SourceID:           src,
		Url:                norm,
		UrlHash:            feeds.Hash(norm),
		Title:              strings.TrimSpace(a.Title),
		Lang:               feeds.DetectLang(a.Title, lang),
		PublishedPrecision: feeds.PrecUnknown, // seendate is crawl time at ~15 min resolution
		FirstSeenAt:        now,
		FetchMethod:        "gdelt",
		GdeltSeendate:      seen,
		Status:             "new",
		Origin:             "live",
		Contaminated:       c.Contam.Is(now),
	}, true
}

// source returns the discovery-only source row of the article's domain.
func (c *Client) source(ctx context.Context, a Article, norm string) (int64, error) {
	domain := strings.ToLower(a.Domain)
	if domain == "" {
		u, _ := url.Parse(norm)
		domain = u.Hostname()
	}
	c.mu.Lock()
	id, ok := c.sources[domain]
	c.mu.Unlock()
	if ok {
		return id, nil
	}
	country, lang := CountryCode(a.SourceCountry), LangCode(a.Language)
	id, err := c.Store.EnsureDiscoveredSource(ctx, db.EnsureDiscoveredSourceParams{
		Name: "gdelt:" + domain, Url: "https://" + domain + "/", Kind: "newspaper",
		Country: country, Lang: lang, Tier: "C", DiscoveredVia: "gdelt",
		GroupKey: country + "|" + lang + "|newspaper", FetchKind: "gdelt",
	})
	if err != nil {
		return 0, fmt.Errorf("ensure source %s: %w", domain, err)
	}
	c.mu.Lock()
	if c.sources == nil {
		c.sources = map[string]int64{}
	}
	c.sources[domain] = id
	c.mu.Unlock()
	return id, nil
}

var langs = map[string]string{
	"english": "en", "japanese": "ja", "chinese": "zh", "korean": "ko", "german": "de",
	"french": "fr", "spanish": "es", "russian": "ru", "italian": "it", "portuguese": "pt",
	"arabic": "ar", "hindi": "hi", "vietnamese": "vi", "thai": "th", "indonesian": "id",
}

// LangCode maps GDELT's English language name to ISO 639-1 (lowercased name if unknown).
func LangCode(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if c, ok := langs[n]; ok {
		return c
	}
	return n
}

var countries = map[string]string{
	"united states": "US", "japan": "JP", "china": "CN", "hong kong": "HK", "taiwan": "TW",
	"united kingdom": "GB", "singapore": "SG", "india": "IN", "australia": "AU", "canada": "CA",
	"germany": "DE", "france": "FR", "switzerland": "CH", "south korea": "KR", "russia": "RU",
}

// CountryCode maps GDELT's English country name to ISO 3166 alpha-2 (name if unknown).
func CountryCode(name string) string {
	if c, ok := countries[strings.ToLower(strings.TrimSpace(name))]; ok {
		return c
	}
	return strings.TrimSpace(name)
}

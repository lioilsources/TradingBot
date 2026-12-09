// Package akshare consumes the Chinese 7×24 news lines served by
// akshare-sidecar at ${AKSHARE_URL}/news/{function}.
package akshare

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

// Prefix marks AKShare sources in sources.yaml: url = "akshare:<function>".
const Prefix = "akshare:"

// Item is one element of the sidecar response array.
type Item struct {
	Title       string `json:"title"`
	Content     string `json:"content"`
	PublishedAt string `json:"published_at"`
	URL         string `json:"url"`
}

// Poller polls one AKShare news function.
type Poller struct {
	Src     db.Source
	BaseURL string // AKSHARE_URL
	Store   feeds.Store
	Clock   clock.Clock
	HTTP    *http.Client
	Contam  feeds.Contamination
	Log     *slog.Logger
}

// Function returns the AKShare function name of the source.
func (p *Poller) Function() string { return strings.TrimPrefix(p.Src.Url, Prefix) }

// Run polls until ctx is done.
func (p *Poller) Run(ctx context.Context) error {
	return feeds.Loop(ctx, p.Clock, time.Duration(p.Src.PollIntervalS)*time.Second, func(ctx context.Context) {
		start := p.Clock.Now()
		n, err := p.Poll(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			p.Log.Warn("akshare poll failed", "source", p.Src.Name, "err", err)
		}
		if herr := feeds.Health(ctx, p.Store, p.Src.ID, start, n, p.Clock.Now().Sub(start), err); herr != nil {
			p.Log.Error("feed health", "source", p.Src.Name, "err", herr)
		}
	})
}

// Poll fetches the line once and returns the number of new articles.
func (p *Poller) Poll(ctx context.Context) (int, error) {
	u := strings.TrimRight(p.BaseURL, "/") + "/news/" + url.PathEscape(p.Function())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, fmt.Errorf("request: %w", err)
	}
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("get %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("sidecar http %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return 0, fmt.Errorf("read: %w", err)
	}
	rows, err := Parse(b, p.Src, p.Function(), p.Clock.Now(), p.Contam)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range rows {
		isNew, err := feeds.Insert(ctx, p.Store, a)
		if err != nil {
			return n, err
		}
		if isNew {
			n++
		}
	}
	return n, nil
}

// Parse decodes the sidecar JSON into article rows. Lines without a URL get a
// stable synthetic one (akshare:<function>/<hash>) so url_hash dedupes them.
func Parse(b []byte, src db.Source, function string, now time.Time, contam feeds.Contamination) ([]db.InsertArticleParams, error) {
	var items []Item
	if err := json.Unmarshal(b, &items); err != nil {
		return nil, fmt.Errorf("decode sidecar json: %w", err)
	}
	loc, err := time.LoadLocation(src.Tz)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600) // sidecar lines are Beijing time
	}
	out := make([]db.InsertArticleParams, 0, len(items))
	for _, it := range items {
		content := strings.TrimSpace(it.Content)
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = feeds.Truncate(firstSentence(content), 200)
		}
		if title == "" {
			continue
		}
		link := ""
		if it.URL != "" {
			link, _ = feeds.NormalizeURL(it.URL)
		}
		if link == "" {
			link = Prefix + function + "/" + feeds.Hash(it.PublishedAt + "\x00" + title + "\x00" + content)[:32]
		}
		pub := parseTime(it.PublishedAt, loc)
		prec := feeds.Precision(pub, it.PublishedAt, now)
		fetched := now
		out = append(out, db.InsertArticleParams{
			SourceID:           src.ID,
			Url:                link,
			UrlHash:            feeds.Hash(link),
			Title:              title,
			Lead:               feeds.Truncate(content, 1000),
			Body:               content,
			Lang:               feeds.DetectLang(title+" "+content, src.Lang),
			PublishedAt:        pub,
			PublishedPrecision: prec,
			FirstSeenAt:        now,
			FetchedAt:          &fetched,
			FetchMethod:        "akshare",
			ContentHash:        feeds.Hash(content),
			Status:             "fetched",
			Origin:             "live",
			Contaminated:       contam.Is(feeds.EffectiveTime(pub, prec, now)),
		})
	}
	return out, nil
}

var layouts = []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006/01/02 15:04:05", time.DateOnly}

// parseTime accepts RFC 3339 or local wall time in loc.
func parseTime(s string, loc *time.Location) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}

func firstSentence(s string) string {
	if i := strings.IndexAny(s, "。！？\n"); i > 0 {
		return s[:i]
	}
	return s
}

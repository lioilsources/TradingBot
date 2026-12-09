// Package rss polls RSS/Atom feeds with conditional GET and stores new items.
package rss

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

const maxFeedBytes = 10 << 20

// Poller polls one feed source.
type Poller struct {
	Src    db.Source
	Store  feeds.Store
	Clock  clock.Clock
	HTTP   *http.Client
	UA     string
	Contam feeds.Contamination
	Log    *slog.Logger
}

// Run polls until ctx is done.
func (p *Poller) Run(ctx context.Context) error {
	return feeds.Loop(ctx, p.Clock, time.Duration(p.Src.PollIntervalS)*time.Second, func(ctx context.Context) {
		start := p.Clock.Now()
		n, err := p.Poll(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			p.Log.Warn("rss poll failed", "source", p.Src.Name, "err", err)
		}
		if herr := feeds.Health(ctx, p.Store, p.Src.ID, start, n, p.Clock.Now().Sub(start), err); herr != nil {
			p.Log.Error("feed health", "source", p.Src.Name, "err", herr)
		}
	})
}

// Poll fetches the feed once and returns the number of new articles.
func (p *Poller) Poll(ctx context.Context) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Src.Url, nil)
	if err != nil {
		return 0, fmt.Errorf("request: %w", err)
	}
	req.Header.Set("User-Agent", p.UA)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5")
	if p.Src.Etag != nil {
		req.Header.Set("If-None-Match", *p.Src.Etag)
	}
	if p.Src.LastModified != nil {
		req.Header.Set("If-Modified-Since", *p.Src.LastModified)
	}
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("get: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes))
	if err != nil {
		return 0, fmt.Errorf("read body: %w", err)
	}
	items, err := Parse(body, p.Src, p.Clock.Now(), p.Contam)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range items {
		isNew, err := feeds.Insert(ctx, p.Store, a)
		if err != nil {
			return n, err
		}
		if isNew {
			n++
		}
	}
	p.saveCache(ctx, resp.Header.Get("ETag"), resp.Header.Get("Last-Modified"))
	return n, nil
}

// saveCache stores validators only after the items were stored, so a failed
// insert is retried with a full GET.
func (p *Poller) saveCache(ctx context.Context, etag, lm string) {
	if etag == deref(p.Src.Etag) && lm == deref(p.Src.LastModified) {
		return
	}
	p.Src.Etag, p.Src.LastModified = ptr(etag), ptr(lm)
	err := p.Store.SetSourceCacheHeaders(ctx, db.SetSourceCacheHeadersParams{ID: p.Src.ID, Etag: p.Src.Etag, LastModified: p.Src.LastModified})
	if err != nil {
		p.Log.Warn("save cache headers", "source", p.Src.Name, "err", err)
	}
}

// Parse turns a feed document into article rows first seen at now.
func Parse(body []byte, src db.Source, now time.Time, contam feeds.Contamination) ([]db.InsertArticleParams, error) {
	f, err := gofeed.NewParser().Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse feed: %w", err)
	}
	out := make([]db.InsertArticleParams, 0, len(f.Items))
	for _, it := range f.Items {
		if a, ok := item(it, src, now, contam); ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func item(it *gofeed.Item, src db.Source, now time.Time, contam feeds.Contamination) (db.InsertArticleParams, bool) {
	link := strings.TrimSpace(it.Link)
	if link == "" && strings.HasPrefix(it.GUID, "http") {
		link = it.GUID
	}
	norm, err := feeds.NormalizeURL(link)
	if err != nil {
		return db.InsertArticleParams{}, false
	}
	title := feeds.StripHTML(it.Title)
	lead := feeds.Truncate(feeds.StripHTML(it.Description), 1000)
	if title == "" {
		if lead == "" {
			return db.InsertArticleParams{}, false
		}
		title = feeds.Truncate(lead, 200)
	}
	pub, raw := it.PublishedParsed, it.Published
	if pub == nil {
		pub, raw = it.UpdatedParsed, it.Updated
	}
	if pub != nil {
		t := pub.UTC()
		pub = &t
	}
	prec := feeds.Precision(pub, raw, now)
	return db.InsertArticleParams{
		SourceID:           src.ID,
		Url:                norm,
		UrlHash:            feeds.Hash(norm),
		Title:              title,
		Lead:               lead,
		Lang:               feeds.DetectLang(title+" "+lead, src.Lang),
		PublishedAt:        pub,
		PublishedPrecision: prec,
		FirstSeenAt:        now,
		FetchMethod:        "rss",
		Status:             "new",
		Origin:             "live",
		Contaminated:       contam.Is(feeds.EffectiveTime(pub, prec, now)),
	}, true
}

func ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

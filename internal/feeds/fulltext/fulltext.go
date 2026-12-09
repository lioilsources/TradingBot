// Package fulltext downloads article pages of non-paywalled sources and
// extracts the main text with go-readability (plan ch. 7 steps 2–3).
package fulltext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	readability "github.com/go-shiori/go-readability"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

const (
	maxPageBytes = 5 << 20
	robotsTTL    = 24 * time.Hour
	minBodyRunes = 200 // shorter extractions are treated as failures
)

// ErrRobots means robots.txt disallows the page.
var ErrRobots = errors.New("disallowed by robots.txt")

// Store is what the worker pool needs from db.Queries.
type Store interface {
	ClaimArticlesForFullText(ctx context.Context, limit int32) ([]db.ClaimArticlesForFullTextRow, error)
	ResetFetchingArticles(ctx context.Context) (int64, error)
	SetArticleBody(ctx context.Context, arg db.SetArticleBodyParams) error
}

// Pool claims new articles and fills their body.
type Pool struct {
	Store   Store
	Clock   clock.Clock
	HTTP    *http.Client
	UA      string
	Workers int           // 2–4
	HostGap time.Duration // minimum time between requests to one host
	Idle    time.Duration // pause when nothing is claimable
	Log     *slog.Logger

	mu     sync.Mutex
	robots map[string]robotsEntry
	next   map[string]time.Time // host → earliest next request
}

type robotsEntry struct {
	r       *Robots
	fetched time.Time
}

// Run processes articles until ctx is done.
func (p *Pool) Run(ctx context.Context) error {
	if p.Workers <= 0 {
		p.Workers = 3
	}
	if p.HostGap <= 0 {
		p.HostGap = 5 * time.Second
	}
	if p.Idle <= 0 {
		p.Idle = 10 * time.Second
	}
	if n, err := p.Store.ResetFetchingArticles(ctx); err != nil {
		return fmt.Errorf("reset fetching: %w", err)
	} else if n > 0 {
		p.Log.Info("fulltext: requeued interrupted articles", "n", n)
	}
	jobs := make(chan db.ClaimArticlesForFullTextRow)
	var wg sync.WaitGroup
	for range p.Workers {
		wg.Go(func() {
			for a := range jobs {
				p.process(ctx, a)
			}
		})
	}
	defer wg.Wait()
	defer close(jobs)
	for {
		rows, err := p.Store.ClaimArticlesForFullText(ctx, int32(p.Workers*4))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.Log.Error("fulltext claim", "err", err)
		}
		for _, a := range rows {
			select {
			case jobs <- a:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if len(rows) == 0 {
			if err := p.Clock.Sleep(ctx, p.Idle); err != nil {
				return err
			}
		}
	}
}

func (p *Pool) process(ctx context.Context, a db.ClaimArticlesForFullTextRow) {
	text, err := p.Extract(ctx, a.Url)
	now := p.Clock.Now()
	row := db.SetArticleBodyParams{ID: a.ID, FetchedAt: &now, Status: "fetched"}
	if err != nil {
		if ctx.Err() != nil {
			return // left in fetching; requeued on next start
		}
		p.Log.Debug("fulltext failed", "id", a.ID, "url", a.Url, "err", err)
		row.Status = "fulltext_failed"
	} else {
		fallback := a.Lang
		if fallback == "" {
			fallback = a.SourceLang
		}
		row.Body, row.ContentHash, row.Lang = text, feeds.Hash(text), feeds.DetectLang(text, fallback)
	}
	if err := p.Store.SetArticleBody(ctx, row); err != nil {
		p.Log.Error("fulltext store", "id", a.ID, "err", err)
	}
}

// Extract downloads pageURL (respecting robots.txt and the host gap) and
// returns its main text.
func (p *Pool) Extract(ctx context.Context, pageURL string) (string, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}
	r, err := p.robotsFor(ctx, u)
	if err != nil {
		return "", err
	}
	if !r.Allowed(u.RequestURI()) {
		return "", ErrRobots
	}
	body, final, err := p.get(ctx, u.String())
	if err != nil {
		return "", err
	}
	art, err := readability.FromReader(bytes.NewReader(body), final)
	if err != nil {
		return "", fmt.Errorf("readability: %w", err)
	}
	text := strings.TrimSpace(art.TextContent)
	if len([]rune(text)) < minBodyRunes {
		return "", fmt.Errorf("extracted text too short (%d runes)", len([]rune(text)))
	}
	return text, nil
}

// robotsFor returns the cached rules of u's host; a missing robots.txt (4xx)
// allows everything, a 5xx or network error blocks for now.
func (p *Pool) robotsFor(ctx context.Context, u *url.URL) (*Robots, error) {
	key := u.Scheme + "://" + u.Host
	now := p.Clock.Now()
	p.mu.Lock()
	e, ok := p.robots[key]
	p.mu.Unlock()
	if ok && now.Sub(e.fetched) < robotsTTL {
		return e.r, nil
	}
	body, _, err := p.get(ctx, key+"/robots.txt")
	var r *Robots
	var se statusError
	switch {
	case err == nil:
		r = ParseRobots(bytes.NewReader(body), agentToken(p.UA))
	case errors.As(err, &se) && se.code >= 400 && se.code < 500:
		r = &Robots{}
	default:
		return nil, fmt.Errorf("robots.txt %s: %w", u.Host, err)
	}
	p.mu.Lock()
	if p.robots == nil {
		p.robots = map[string]robotsEntry{}
	}
	p.robots[key] = robotsEntry{r: r, fetched: now}
	p.mu.Unlock()
	return r, nil
}

type statusError struct{ code int }

func (e statusError) Error() string { return fmt.Sprintf("http %d", e.code) }

// get waits for the host's rate limit slot and downloads url.
func (p *Pool) get(ctx context.Context, rawURL string) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("request: %w", err)
	}
	if err := p.waitHost(ctx, req.URL.Host); err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", p.UA)
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("get: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, statusError{resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("read: %w", err)
	}
	return b, resp.Request.URL, nil
}

// waitHost reserves the next request slot for host and sleeps until it.
func (p *Pool) waitHost(ctx context.Context, host string) error {
	p.mu.Lock()
	if p.next == nil {
		p.next = map[string]time.Time{}
	}
	now := p.Clock.Now()
	slot := p.next[host]
	if slot.Before(now) {
		slot = now
	}
	p.next[host] = slot.Add(p.HostGap)
	p.mu.Unlock()
	return p.Clock.Sleep(ctx, slot.Sub(now))
}

// agentToken is the product token of a User-Agent ("tradingbot-research/0.1" → "tradingbot-research").
func agentToken(ua string) string {
	tok, _, _ := strings.Cut(strings.TrimSpace(ua), "/")
	tok, _, _ = strings.Cut(tok, " ")
	return tok
}

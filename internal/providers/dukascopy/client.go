package dukascopy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
)

// BaseURL is the public datafeed root.
const BaseURL = "https://datafeed.dukascopy.com/datafeed"

// Client downloads hourly files sequentially with a pause between requests
// and retries transient errors (the feed often answers 503 under load).
type Client struct {
	HTTP      *http.Client
	Clock     clock.Clock
	Log       *slog.Logger
	BaseURL   string
	UserAgent string
	Delay     time.Duration // pause between requests
	Retries   int
	// Cooldown is the pause after HTTP 429; the feed throttles per IP with
	// no Retry-After and no published limit (DECISIONS.md).
	Cooldown time.Duration
	// Skip reports hours that need no download (market closed).
	Skip func(kind string, hour time.Time) bool

	mu   sync.Mutex // one request at a time across all callers
	last time.Time
}

// New returns a client with polite defaults.
func New(c clock.Clock, userAgent string, log *slog.Logger) *Client {
	return &Client{
		HTTP: &http.Client{Timeout: 60 * time.Second}, Clock: c, Log: log,
		BaseURL: BaseURL, UserAgent: userAgent, Delay: 3 * time.Second, Retries: 10, Cooldown: 5 * time.Minute,
		Skip: func(kind string, h time.Time) bool { return !providers.HourOpen(kind, h) },
	}
}

func (c *Client) Name() string { return Provider }

// HourURL builds the file URL; months are zero-based in the datafeed.
func (c *Client) HourURL(symbol string, hour time.Time) string {
	h := hour.UTC()
	return fmt.Sprintf("%s/%s/%04d/%02d/%02d/%02dh_ticks.bi5", c.BaseURL, symbol, h.Year(), int(h.Month())-1, h.Day(), h.Hour())
}

var (
	errTransient   = errors.New("transient")
	errRateLimited = errors.New("rate limited")
)

// FetchHour downloads one hourly file; 404 and an empty body mean no ticks.
func (c *Client) FetchHour(ctx context.Context, symbol string, hour time.Time) ([]byte, error) {
	url := c.HourURL(symbol, hour)
	c.mu.Lock()
	defer c.mu.Unlock()
	var lastErr error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		wait := c.Delay
		if attempt > 0 {
			// 2 s … 5 min: outages of 503s and TLS timeouts last minutes.
			wait = min(time.Duration(1<<min(attempt, 9))*time.Second, 5*time.Minute)
			if errors.Is(lastErr, errRateLimited) {
				wait = c.Cooldown
			}
		}
		if d := c.last.Add(wait).Sub(c.Clock.Now()); d > 0 {
			if err := c.Clock.Sleep(ctx, d); err != nil {
				return nil, err
			}
		}
		b, err := c.get(ctx, url)
		c.last = c.Clock.Now()
		if err == nil || !errors.Is(err, errTransient) {
			return b, err
		}
		lastErr = err
		if errors.Is(err, errRateLimited) {
			c.Log.Warn("dukascopy rate limited, cooling down", "cooldown", c.Cooldown)
		}
		c.Log.Debug("dukascopy retry", "url", url, "attempt", attempt+1, "err", err)
	}
	return nil, fmt.Errorf("dukascopy %s: giving up: %w", url, lastErr)
}

func (c *Client) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", errTransient, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("%w: %w: status 429", errTransient, errRateLimited)
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: status %d", errTransient, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("dukascopy %s: status %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: read body: %w", errTransient, err)
	}
	return b, nil
}

// Hour downloads and aggregates one hour of inst.
func (c *Client) Hour(ctx context.Context, inst config.Instrument, hour time.Time) ([]providers.Bar, error) {
	sym := providers.Symbol(inst, Provider)
	if sym == "" || inst.PointValue <= 0 {
		return nil, fmt.Errorf("dukascopy: %s has no symbol or point_value", inst.ID)
	}
	b, err := c.FetchHour(ctx, sym, hour)
	if err != nil {
		return nil, err
	}
	ticks, err := ParseBi5(b, hour, inst.PointValue)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", sym, hour.Format(time.RFC3339), err)
	}
	return Aggregate(inst.ID, ticks), nil
}

// Bars fetches every hour overlapping [from, to), skipping closed hours.
func (c *Client) Bars(ctx context.Context, inst config.Instrument, from, to time.Time) ([]providers.Bar, error) {
	var out []providers.Bar
	for h := from.UTC().Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
		if c.Skip != nil && c.Skip(inst.Kind, h) {
			continue
		}
		bars, err := c.Hour(ctx, inst, h)
		if err != nil {
			return out, err
		}
		for _, b := range bars {
			if !b.TS.Before(from) && b.TS.Before(to) {
				out = append(out, b)
			}
		}
	}
	return out, nil
}

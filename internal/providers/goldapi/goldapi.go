// Package goldapi polls the free gold-api.com spot endpoint (no key) and
// stores one mid-only snapshot bar per minute.
package goldapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
)

// Provider is the price_bars.provider value.
const Provider = "goldapi"

const baseURL = "https://api.gold-api.com"

// Quote is the /price/{symbol} response (verified 2026-12-08).
type Quote struct {
	Name      string    `json:"name"`
	Symbol    string    `json:"symbol"`
	Price     float64   `json:"price"`
	Currency  string    `json:"currency"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Client fetches spot snapshots.
type Client struct {
	HTTP      *http.Client
	Clock     clock.Clock
	BaseURL   string
	UserAgent string
}

func New(c clock.Clock, userAgent string) *Client {
	return &Client{HTTP: &http.Client{Timeout: 20 * time.Second}, Clock: c, BaseURL: baseURL, UserAgent: userAgent}
}

func (c *Client) Name() string { return Provider }

// Decode parses a /price response.
func Decode(r io.Reader) (Quote, error) {
	var q Quote
	if err := json.NewDecoder(r).Decode(&q); err != nil {
		return q, fmt.Errorf("goldapi decode: %w", err)
	}
	if q.Price <= 0 {
		return q, fmt.Errorf("goldapi: no price in response for %q", q.Symbol)
	}
	return q, nil
}

// Bars returns the current snapshot as one bar; the range is ignored. The
// bar minute is the quote's updatedAt (poll time if missing).
func (c *Client) Bars(ctx context.Context, inst config.Instrument, _, _ time.Time) ([]providers.Bar, error) {
	sym := providers.Symbol(inst, Provider)
	if sym == "" {
		return nil, fmt.Errorf("goldapi: %s not mapped", inst.ID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/price/"+sym, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("goldapi %s: %w", sym, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("goldapi %s: status %d", sym, resp.StatusCode)
	}
	q, err := Decode(resp.Body)
	if err != nil {
		return nil, err
	}
	ts := q.UpdatedAt
	if ts.IsZero() {
		ts = c.Clock.Now()
	}
	return []providers.Bar{providers.MidBar(inst.ID, Provider, ts, q.Price, 1)}, nil
}

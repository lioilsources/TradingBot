// Package oanda reads M1 bid/ask candles from the OANDA v20 *practice* REST
// API. It is read-only: no order, trade or position endpoint is implemented.
package oanda

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
)

// Provider is the price_bars.provider value.
const Provider = "oanda"

// PracticeURL is the only host used (plan ch. 3: practice tokens only).
const PracticeURL = "https://api-fxpractice.oanda.com"

// Client is active only when a token is configured.
type Client struct {
	HTTP      *http.Client
	BaseURL   string
	Token     string
	UserAgent string
}

// New returns nil when token is empty (provider switched off).
func New(token, userAgent string) *Client {
	if token == "" {
		return nil
	}
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, BaseURL: PracticeURL, Token: token, UserAgent: userAgent}
}

func (c *Client) Name() string { return Provider }

type ohlc struct{ O, H, L, C string }

type candle struct {
	Complete bool      `json:"complete"`
	Volume   int32     `json:"volume"`
	Time     time.Time `json:"time"`
	Bid      *ohlc     `json:"bid"`
	Ask      *ohlc     `json:"ask"`
}

type candlesResponse struct {
	Instrument string   `json:"instrument"`
	Candles    []candle `json:"candles"`
}

// Decode parses a candles response into complete bars of instrument.
func Decode(r io.Reader, instrument string) ([]providers.Bar, error) {
	var resp candlesResponse
	if err := json.NewDecoder(r).Decode(&resp); err != nil {
		return nil, fmt.Errorf("oanda decode: %w", err)
	}
	var bars []providers.Bar
	for _, c := range resp.Candles {
		if !c.Complete || c.Bid == nil || c.Ask == nil {
			continue
		}
		v, err := parseAll(c.Bid.O, c.Bid.H, c.Bid.L, c.Bid.C, c.Ask.O, c.Ask.H, c.Ask.L, c.Ask.C)
		if err != nil {
			return nil, fmt.Errorf("oanda candle %s: %w", c.Time, err)
		}
		bars = append(bars, providers.Bar{
			Instrument: instrument, Provider: Provider, TS: c.Time.UTC(),
			BidO: v[0], BidH: v[1], BidL: v[2], BidC: v[3], AskO: v[4], AskH: v[5], AskL: v[6], AskC: v[7],
			MidC: (v[3] + v[7]) / 2, Spread: v[7] - v[3], NTicks: c.Volume,
		})
	}
	return bars, nil
}

func parseAll(s ...string) ([]float64, error) {
	out := make([]float64, len(s))
	for i, x := range s {
		f, err := strconv.ParseFloat(x, 64)
		if err != nil {
			return nil, err
		}
		out[i] = f
	}
	return out, nil
}

// Bars fetches complete M1 candles starting at from (at most 500 per call).
func (c *Client) Bars(ctx context.Context, inst config.Instrument, from, to time.Time) ([]providers.Bar, error) {
	sym := providers.Symbol(inst, Provider)
	if sym == "" {
		return nil, fmt.Errorf("oanda: %s not mapped", inst.ID)
	}
	q := url.Values{"granularity": {"M1"}, "price": {"BA"}, "from": {from.UTC().Format(time.RFC3339)}, "count": {"500"}}
	u := fmt.Sprintf("%s/v3/instruments/%s/candles?%s", c.BaseURL, url.PathEscape(sym), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept-Datetime-Format", "RFC3339")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oanda %s: %w", sym, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("oanda %s: status %d: %s", sym, resp.StatusCode, b)
	}
	bars, err := Decode(resp.Body, inst.ID)
	if err != nil {
		return nil, err
	}
	out := bars[:0]
	for _, b := range bars {
		if b.TS.Before(to) {
			out = append(out, b)
		}
	}
	return out, nil
}

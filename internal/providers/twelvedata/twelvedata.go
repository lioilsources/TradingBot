// Package twelvedata is the optional FX fallback (Basic plan: 8 credits/min,
// 800/day). It is used only when TWELVEDATA_KEY is set and OANDA is not.
package twelvedata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
)

// Provider is the price_bars.provider value.
const Provider = "twelvedata"

// MinInterval keeps one request per 7.5 s, i.e. at most 8 credits/min.
const MinInterval = 7500 * time.Millisecond

type Client struct {
	HTTP    *http.Client
	Clock   clock.Clock
	BaseURL string
	Key     string
	last    time.Time
}

// New returns nil when key is empty (provider switched off).
func New(c clock.Clock, key string) *Client {
	if key == "" {
		return nil
	}
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Clock: c, BaseURL: "https://api.twelvedata.com", Key: key}
}

func (c *Client) Name() string { return Provider }

type response struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	Values  []struct {
		Datetime string `json:"datetime"`
		Close    string `json:"close"`
	} `json:"values"`
}

// Decode parses a time_series response (timezone=UTC) into mid-only bars.
func Decode(r io.Reader, instrument string) ([]providers.Bar, error) {
	var resp response
	if err := json.NewDecoder(r).Decode(&resp); err != nil {
		return nil, fmt.Errorf("twelvedata decode: %w", err)
	}
	if resp.Status != "ok" {
		return nil, fmt.Errorf("twelvedata: %s", resp.Message)
	}
	bars := make([]providers.Bar, 0, len(resp.Values))
	for _, v := range resp.Values {
		ts, err := time.Parse(time.DateTime, v.Datetime)
		if err != nil {
			return nil, fmt.Errorf("twelvedata time %q: %w", v.Datetime, err)
		}
		px, err := strconv.ParseFloat(v.Close, 64)
		if err != nil {
			return nil, fmt.Errorf("twelvedata close %q: %w", v.Close, err)
		}
		bars = append(bars, providers.MidBar(instrument, Provider, ts, px, 0))
	}
	return bars, nil
}

// Bars fetches the last few 1min bars and keeps completed ones in [from, to).
func (c *Client) Bars(ctx context.Context, inst config.Instrument, from, to time.Time) ([]providers.Bar, error) {
	sym := providers.Symbol(inst, Provider)
	if sym == "" {
		return nil, fmt.Errorf("twelvedata: %s not mapped", inst.ID)
	}
	if d := c.last.Add(MinInterval).Sub(c.Clock.Now()); d > 0 {
		if err := c.Clock.Sleep(ctx, d); err != nil {
			return nil, err
		}
	}
	c.last = c.Clock.Now()
	q := url.Values{"symbol": {sym}, "interval": {"1min"}, "outputsize": {"10"}, "timezone": {"UTC"}, "apikey": {c.Key}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/time_series?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("twelvedata %s: request failed", sym) // the URL carries the key
	}
	defer resp.Body.Close()
	bars, err := Decode(resp.Body, inst.ID)
	if err != nil {
		return nil, err
	}
	out := bars[:0]
	for _, b := range bars {
		if !b.TS.Before(from) && b.TS.Before(to) {
			out = append(out, b)
		}
	}
	return out, nil
}

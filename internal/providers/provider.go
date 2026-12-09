// Package providers defines price adapters (plan ch. 5.2) and the bar type
// stored in price_bars.
package providers

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

// Bar is one 1-minute row of price_bars. Missing bid/ask/spread values are
// NaN and are stored as NULL (snapshot providers only know a mid price).
type Bar struct {
	Instrument             string
	TS                     time.Time // minute start, UTC
	Provider               string
	BidO, BidH, BidL, BidC float64
	AskO, AskH, AskL, AskC float64
	MidC                   float64
	Spread                 float64
	NTicks                 int32
}

// MidBar returns a bar that only carries a mid price.
func MidBar(instrument, provider string, ts time.Time, mid float64, nTicks int32) Bar {
	n := math.NaN()
	return Bar{Instrument: instrument, Provider: provider, TS: ts.UTC().Truncate(time.Minute),
		BidO: n, BidH: n, BidL: n, BidC: n, AskO: n, AskH: n, AskL: n, AskC: n,
		MidC: mid, Spread: n, NTicks: nTicks}
}

// PriceProvider is a price adapter. Bars returns completed 1-minute bars in
// [from, to); snapshot providers ignore the range and return the latest bar.
type PriceProvider interface {
	Name() string
	Bars(ctx context.Context, inst config.Instrument, from, to time.Time) ([]Bar, error)
}

// Symbol returns the provider symbol of inst, or "" when not mapped.
func Symbol(inst config.Instrument, provider string) string { return inst.Providers[provider] }

// UpsertBars writes bars in chunks with one multi-row upsert per chunk.
func UpsertBars(ctx context.Context, q *db.Queries, bars []Bar) (int64, error) {
	const chunk = 5000
	var total int64
	for len(bars) > 0 {
		n := min(chunk, len(bars))
		p := toParams(bars[:n])
		rows, err := q.UpsertPriceBars(ctx, p)
		if err != nil {
			return total, fmt.Errorf("upsert price bars: %w", err)
		}
		total += rows
		bars = bars[n:]
	}
	return total, nil
}

func toParams(bars []Bar) db.UpsertPriceBarsParams {
	n := len(bars)
	p := db.UpsertPriceBarsParams{
		Instrument: make([]string, n), Ts: make([]time.Time, n), Provider: make([]string, n),
		BidO: make([]float64, n), BidH: make([]float64, n), BidL: make([]float64, n), BidC: make([]float64, n),
		AskO: make([]float64, n), AskH: make([]float64, n), AskL: make([]float64, n), AskC: make([]float64, n),
		MidC: make([]float64, n), Spread: make([]float64, n), NTicks: make([]int32, n),
	}
	for i, b := range bars {
		p.Instrument[i], p.Ts[i], p.Provider[i] = b.Instrument, b.TS.UTC(), b.Provider
		p.BidO[i], p.BidH[i], p.BidL[i], p.BidC[i] = b.BidO, b.BidH, b.BidL, b.BidC
		p.AskO[i], p.AskH[i], p.AskL[i], p.AskC[i] = b.AskO, b.AskH, b.AskL, b.AskC
		p.MidC[i], p.Spread[i], p.NTicks[i] = b.MidC, b.Spread, b.NTicks
	}
	return p
}

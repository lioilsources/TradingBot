package main

import (
	"context"
	"time"

	"github.com/lioilsources/TradingBot/internal/alerts"
	"github.com/lioilsources/TradingBot/internal/providers"
)

// maxGap is the allowed bar age per live provider. Twelve Data is polled every
// 4 min (free-tier credits), so its newest bar is routinely 5–8 min old.
var maxGap = map[string]time.Duration{"twelvedata": 15 * time.Minute}

// livePrices returns the latest bar of each live provider (not dukascopy,
// which lags by about an hour by design).
func (o *orch) livePrices(ctx context.Context, now time.Time) ([]alerts.Price, error) {
	rows, err := o.st.Pool.Query(ctx, `SELECT instrument, provider, max(ts) FROM price_bars
		WHERE provider <> 'dukascopy' AND ts > $1 GROUP BY instrument, provider`, now.Add(-7*24*time.Hour))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []alerts.Price
	for rows.Next() {
		var p alerts.Price
		if err := rows.Scan(&p.Instrument, &p.Provider, &p.LastTs); err != nil {
			return nil, err
		}
		kind := o.kinds[p.Instrument]
		p.MarketOpen = providers.MarketOpen(kind, p.LastTs) && providers.MarketOpen(kind, now)
		p.MaxGap = maxGap[p.Provider]
		out = append(out, p)
	}
	return out, rows.Err()
}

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

// livePricesSQL walks the distinct (provider, instrument) pairs with a skip
// scan over price_bars_provider_ts_idx and takes each pair's newest bar from
// the same index. The plain "provider <> 'dukascopy' GROUP BY" form can't use
// the index and read the whole table every minute (40+ s on the NAS disks).
const livePricesSQL = `WITH RECURSIVE pairs AS (
	(SELECT provider, instrument FROM price_bars ORDER BY provider, instrument LIMIT 1)
	UNION ALL
	SELECT n.provider, n.instrument FROM pairs p CROSS JOIN LATERAL (
		SELECT provider, instrument FROM price_bars
		WHERE (provider, instrument) > (p.provider, p.instrument)
		ORDER BY provider, instrument LIMIT 1) n
)
SELECT pr.instrument, pr.provider, b.ts FROM pairs pr
CROSS JOIN LATERAL (
	SELECT ts FROM price_bars
	WHERE provider = pr.provider AND instrument = pr.instrument AND ts > $1
	ORDER BY ts DESC LIMIT 1) b
WHERE pr.provider <> 'dukascopy'`

// livePrices returns the latest bar of each live provider (not dukascopy,
// which lags by about an hour by design).
func (o *orch) livePrices(ctx context.Context, now time.Time) ([]alerts.Price, error) {
	rows, err := o.st.Pool.Query(ctx, livePricesSQL, now.Add(-7*24*time.Hour))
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

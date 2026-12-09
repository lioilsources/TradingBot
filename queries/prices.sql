-- name: UpsertPriceBars :execrows
-- Multi-row upsert from parallel arrays. NaN stands for NULL in the float
-- arrays (Go []float64 cannot carry NULL); Postgres treats NaN = NaN.
-- Equal-length unnest calls in one select list are zipped row by row.
INSERT INTO price_bars AS p (instrument, ts, provider, bid_o, bid_h, bid_l, bid_c,
    ask_o, ask_h, ask_l, ask_c, mid_c, spread, n_ticks)
SELECT u.instrument, u.ts, u.provider,
    nullif(u.bid_o, 'NaN'), nullif(u.bid_h, 'NaN'), nullif(u.bid_l, 'NaN'), nullif(u.bid_c, 'NaN'),
    nullif(u.ask_o, 'NaN'), nullif(u.ask_h, 'NaN'), nullif(u.ask_l, 'NaN'), nullif(u.ask_c, 'NaN'),
    u.mid_c, nullif(u.spread, 'NaN'), u.n_ticks
FROM (SELECT
    unnest(sqlc.arg(instrument)::text[]) AS instrument, unnest(sqlc.arg(ts)::timestamptz[]) AS ts,
    unnest(sqlc.arg(provider)::text[]) AS provider,
    unnest(sqlc.arg(bid_o)::float8[]) AS bid_o, unnest(sqlc.arg(bid_h)::float8[]) AS bid_h,
    unnest(sqlc.arg(bid_l)::float8[]) AS bid_l, unnest(sqlc.arg(bid_c)::float8[]) AS bid_c,
    unnest(sqlc.arg(ask_o)::float8[]) AS ask_o, unnest(sqlc.arg(ask_h)::float8[]) AS ask_h,
    unnest(sqlc.arg(ask_l)::float8[]) AS ask_l, unnest(sqlc.arg(ask_c)::float8[]) AS ask_c,
    unnest(sqlc.arg(mid_c)::float8[]) AS mid_c, unnest(sqlc.arg(spread)::float8[]) AS spread,
    unnest(sqlc.arg(n_ticks)::int[]) AS n_ticks
) AS u
ON CONFLICT (instrument, ts, provider) DO UPDATE SET
    bid_o = EXCLUDED.bid_o, bid_h = EXCLUDED.bid_h, bid_l = EXCLUDED.bid_l, bid_c = EXCLUDED.bid_c,
    ask_o = EXCLUDED.ask_o, ask_h = EXCLUDED.ask_h, ask_l = EXCLUDED.ask_l, ask_c = EXCLUDED.ask_c,
    mid_c = EXCLUDED.mid_c, spread = EXCLUDED.spread, n_ticks = EXCLUDED.n_ticks;

-- name: LatestBarTS :one
-- Latest stored bar; 'epoch' when the instrument has no bars from the provider.
SELECT coalesce(max(ts), 'epoch'::timestamptz)::timestamptz AS ts
FROM price_bars WHERE instrument = $1 AND provider = $2;

-- name: CountBars :one
SELECT count(*)::bigint FROM price_bars
WHERE instrument = $1 AND provider = $2 AND ts >= sqlc.arg(from_ts) AND ts < sqlc.arg(to_ts);

-- name: CountBarsPerHour :many
-- Coverage input: bars per UTC hour; compare with providers.ExpectedMinutes.
SELECT date_trunc('hour', ts)::timestamptz AS hour, count(*)::bigint AS n
FROM price_bars
WHERE instrument = $1 AND provider = $2 AND ts >= sqlc.arg(from_ts) AND ts < sqlc.arg(to_ts)
GROUP BY 1 ORDER BY 1;

-- name: SelectPriceBars :many
-- Rows for GET /v1/prices.
SELECT ts, bid_c, ask_c, mid_c, n_ticks FROM price_bars
WHERE instrument = $1 AND provider = $2 AND ts >= sqlc.arg(from_ts) AND ts < sqlc.arg(to_ts)
ORDER BY ts;

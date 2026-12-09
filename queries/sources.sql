-- name: UpsertSource :one
INSERT INTO sources (name, url, kind, country, city, tz, lang, tier, poll_interval_s,
    paywalled, license_note, enabled, discovered_via, group_key, fetch_kind)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (name) DO UPDATE SET url = EXCLUDED.url, kind = EXCLUDED.kind,
    country = EXCLUDED.country, city = EXCLUDED.city, tz = EXCLUDED.tz, lang = EXCLUDED.lang,
    tier = EXCLUDED.tier, poll_interval_s = EXCLUDED.poll_interval_s,
    paywalled = EXCLUDED.paywalled, license_note = EXCLUDED.license_note,
    enabled = EXCLUDED.enabled, group_key = EXCLUDED.group_key, fetch_kind = EXCLUDED.fetch_kind
RETURNING id;

-- name: ListEnabledSources :many
SELECT * FROM sources WHERE enabled ORDER BY id;

-- name: GetSourceByName :one
SELECT * FROM sources WHERE name = $1;

-- name: SetSourceCacheHeaders :exec
UPDATE sources SET etag = $2, last_modified = $3 WHERE id = $1;

-- name: InsertFeedHealth :exec
INSERT INTO feed_health (source_id, ts, ok, n_new, latency_ms, error)
VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (source_id, ts) DO NOTHING;

-- name: FeedHealthSummary :many
-- last_ok is the Unix epoch when the source never succeeded (see store.NilIfEpoch).
-- Share of healthy polls per source in the window and time since last OK.
SELECT s.id, s.name, s.poll_interval_s,
    count(h.*)::bigint AS polls,
    count(h.*) FILTER (WHERE h.ok)::bigint AS ok_polls,
    COALESCE(max(h.ts) FILTER (WHERE h.ok), 'epoch')::timestamptz AS last_ok
FROM sources s LEFT JOIN feed_health h ON h.source_id = s.id AND h.ts >= $1
WHERE s.enabled GROUP BY s.id ORDER BY s.id;

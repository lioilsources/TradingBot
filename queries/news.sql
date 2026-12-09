-- name: EnsureDiscoveredSource :one
-- Creates a discovery-only source (e.g. a GDELT domain) once; never overwrites.
INSERT INTO sources (name, url, kind, country, lang, tier, enabled, discovered_via, group_key, fetch_kind)
VALUES ($1, $2, $3, $4, $5, $6, false, $7, $8, $9)
ON CONFLICT (name) DO UPDATE SET name = sources.name
RETURNING id;

-- name: ClaimArticlesForFullText :many
-- Moves up to $1 RSS articles of non-paywalled sources from new to fetching.
WITH c AS (
    SELECT a.id FROM articles a JOIN sources s ON s.id = a.source_id
    WHERE a.status = 'new' AND NOT s.paywalled AND a.fetch_method = 'rss'
    ORDER BY a.first_seen_at LIMIT $1
    FOR UPDATE OF a SKIP LOCKED
)
UPDATE articles a SET status = 'fetching' FROM c, sources s
WHERE a.id = c.id AND s.id = a.source_id
RETURNING a.id, a.url, a.lang, s.lang AS source_lang;

-- name: ResetFetchingArticles :execrows
-- Returns articles left in fetching by a crashed worker to new.
UPDATE articles SET status = 'new' WHERE status = 'fetching';

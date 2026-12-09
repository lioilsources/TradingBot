-- name: InsertArticle :one
-- Returns the new id; on a known url_hash returns nothing (pgx.ErrNoRows).
INSERT INTO articles (source_id, url, url_hash, title, lead, body, lang, published_at,
    published_precision, first_seen_at, fetched_at, fetch_method, gdelt_seendate,
    content_hash, status, origin, contaminated)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
ON CONFLICT (url_hash) DO NOTHING
RETURNING id;

-- name: ArticlesNeedingFullText :many
SELECT a.id, a.url, a.source_id FROM articles a JOIN sources s ON s.id = a.source_id
WHERE a.status = 'new' AND NOT s.paywalled AND a.fetch_method <> 'akshare'
ORDER BY a.first_seen_at LIMIT $1;

-- name: SetArticleBody :exec
UPDATE articles SET body = $2, lang = COALESCE(NULLIF(sqlc.arg(lang)::text, ''), lang),
    fetched_at = $3, status = $4, content_hash = $5
WHERE id = $1;

-- name: ArticlesNeedingSentiment :many
SELECT id, title, lead, lang FROM articles
WHERE sent_score IS NULL AND first_seen_at >= $1
ORDER BY first_seen_at LIMIT $2;

-- name: SetArticleSentiment :execrows
UPDATE articles SET sent_score = $2 WHERE id = $1 AND sent_score IS NULL;

-- name: SampleArticlesForAudit :many
SELECT a.id, s.name AS source, a.url, a.title, a.published_at, a.published_precision, a.first_seen_at
FROM articles a JOIN sources s ON s.id = a.source_id
WHERE a.first_seen_at >= $1 ORDER BY random() LIMIT $2;

-- Indexes for the two queries that ran every minute as full scans on the NAS.
-- FeedHealthSummary filters feed_health by ts (last 24 h); the primary key
-- (source_id, ts) doesn't serve a ts range, so it read the whole table.
CREATE INDEX IF NOT EXISTS feed_health_ts_idx ON feed_health (ts);
-- ClaimArticlesForFullText takes the oldest new RSS articles; first_seen_idx
-- made it walk every already-processed article first.
CREATE INDEX IF NOT EXISTS articles_rss_new_idx ON articles (first_seen_at)
    WHERE status = 'new' AND fetch_method = 'rss';

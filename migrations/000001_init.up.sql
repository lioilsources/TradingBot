-- Full schema from plan ch. 6. All timestamps are UTC (timestamptz).
-- Every derived row carries run_id; live traffic uses run_id = 'live'.

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE runs (
    id                text PRIMARY KEY,
    kind              text NOT NULL CHECK (kind IN ('live', 'replay', 'sim')),
    clock_start       timestamptz,
    clock_end         timestamptz,
    model_alias       text,
    model_cutoff_date date,
    config            jsonb NOT NULL DEFAULT '{}'::jsonb,
    seed              bigint,
    split             text CHECK (split IN ('dev', 'holdout')),
    holdout_looks     int NOT NULL DEFAULT 0,
    notes             text,
    created_at        timestamptz NOT NULL
);
INSERT INTO runs (id, kind, created_at) VALUES ('live', 'live', '2026-12-08T00:00:00Z');

CREATE TABLE sources (
    id              bigserial PRIMARY KEY,
    name            text NOT NULL UNIQUE,
    url             text NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('official', 'agency', 'newspaper', 'market_commentary', 'squawk', 'aggregator', 'blog')),
    country         text NOT NULL DEFAULT '',
    city            text NOT NULL DEFAULT '',
    tz              text NOT NULL DEFAULT 'UTC',
    lang            text NOT NULL DEFAULT 'en',
    tier            text NOT NULL CHECK (tier IN ('A', 'B', 'C', 'D')),
    poll_interval_s int NOT NULL DEFAULT 60,
    paywalled       boolean NOT NULL DEFAULT false,
    license_note    text NOT NULL DEFAULT '',
    enabled         boolean NOT NULL DEFAULT true,
    discovered_via  text NOT NULL DEFAULT 'config',
    group_key       text NOT NULL DEFAULT '',
    fetch_kind      text NOT NULL DEFAULT 'rss',  -- rss|gdelt|akshare|html
    etag            text,
    last_modified   text
);

CREATE TABLE event_clusters (
    id                 bigserial PRIMARY KEY,
    first_article_id   bigint,
    first_published_at timestamptz,
    first_seen_at      timestamptz,
    centroid           vector,
    n_articles         int NOT NULL DEFAULT 0,
    n_sources          int NOT NULL DEFAULT 0,
    langs              text[] NOT NULL DEFAULT '{}',
    event_type         text
);

CREATE TABLE articles (
    id                  bigserial PRIMARY KEY,
    source_id           bigint NOT NULL REFERENCES sources(id),
    url                 text NOT NULL,
    url_hash            text NOT NULL UNIQUE,
    title               text NOT NULL,
    lead                text NOT NULL DEFAULT '',
    body                text NOT NULL DEFAULT '',
    lang                text NOT NULL DEFAULT '',
    published_at        timestamptz,
    published_precision text NOT NULL DEFAULT 'unknown' CHECK (published_precision IN ('s', 'min', 'date', 'unknown')),
    first_seen_at       timestamptz NOT NULL,
    fetched_at          timestamptz,
    fetch_method        text NOT NULL DEFAULT '',
    gdelt_seendate      timestamptz,
    content_hash        text NOT NULL DEFAULT '',
    embedding           vector,
    cluster_id          bigint REFERENCES event_clusters(id),
    cluster_rank        int,
    prefilter_score     real,
    sent_score          real,
    status              text NOT NULL DEFAULT 'new',  -- new|fetched|fulltext_failed|embedded|filtered_out|analysed
    origin              text NOT NULL DEFAULT 'live' CHECK (origin IN ('live', 'backfill')),
    contaminated        boolean NOT NULL DEFAULT false
);
CREATE INDEX articles_first_seen_idx ON articles (first_seen_at);
CREATE INDEX articles_published_idx ON articles (published_at);
CREATE INDEX articles_status_idx ON articles (status);
CREATE INDEX articles_sent_todo_idx ON articles (first_seen_at) WHERE sent_score IS NULL;

CREATE TABLE price_bars (
    instrument text NOT NULL,
    ts         timestamptz NOT NULL,
    provider   text NOT NULL,
    bid_o double precision, bid_h double precision, bid_l double precision, bid_c double precision,
    ask_o double precision, ask_h double precision, ask_l double precision, ask_c double precision,
    mid_c      double precision NOT NULL,
    spread     double precision,
    n_ticks    int NOT NULL DEFAULT 0,
    PRIMARY KEY (instrument, ts, provider)
);
CREATE INDEX price_bars_provider_ts_idx ON price_bars (provider, instrument, ts DESC);

CREATE TABLE fixings (
    venue      text NOT NULL,
    instrument text NOT NULL,
    date       date NOT NULL,
    slot       text NOT NULL CHECK (slot IN ('AM', 'PM', 'FIX', 'CLOSE')),
    ts         timestamptz,
    value      double precision NOT NULL,
    currency   text NOT NULL,
    unit       text NOT NULL,
    PRIMARY KEY (venue, instrument, date, slot)
);

CREATE TABLE vol_profile (
    instrument   text NOT NULL,
    hour_of_week int NOT NULL CHECK (hour_of_week BETWEEN 0 AND 167),
    var_1m       double precision NOT NULL,
    PRIMARY KEY (instrument, hour_of_week)
);
CREATE TABLE vol_level (
    instrument text NOT NULL,
    date       date NOT NULL,
    level      double precision NOT NULL,
    PRIMARY KEY (instrument, date)
);

CREATE TABLE venues (
    id   text PRIMARY KEY,
    tz   text NOT NULL,
    kind text NOT NULL
);
CREATE TABLE venue_sessions (
    venue       text NOT NULL REFERENCES venues(id),
    dow         int NOT NULL CHECK (dow BETWEEN 0 AND 6),  -- 0 = Sunday, local
    open_local  time NOT NULL,
    close_local time NOT NULL,                              -- close <= open means next local day
    name        text NOT NULL,
    PRIMARY KEY (venue, dow, name)
);
CREATE TABLE venue_holidays (
    venue text NOT NULL REFERENCES venues(id),
    date  date NOT NULL,
    kind  text NOT NULL CHECK (kind IN ('closed', 'half', 'no_night')),
    note  text NOT NULL DEFAULT '',
    PRIMARY KEY (venue, date)
);

CREATE TABLE econ_events (
    id            bigserial PRIMARY KEY,
    ts            timestamptz NOT NULL,
    country       text NOT NULL,
    currency      text NOT NULL DEFAULT '',
    name          text NOT NULL,
    importance    text NOT NULL DEFAULT '',
    forecast      text,
    previous      text,
    actual        text,
    actual_source text,
    surprise_z    double precision,
    UNIQUE (ts, country, name)
);

CREATE TABLE impact_cards (
    id                   bigserial PRIMARY KEY,
    run_id               text NOT NULL REFERENCES runs(id),
    article_id           bigint NOT NULL REFERENCES articles(id),
    role                 text NOT NULL DEFAULT 'champion' CHECK (role IN ('champion', 'challenger', 'control')),
    model_alias          text NOT NULL,
    model_version        text NOT NULL DEFAULT '',
    adapter_version      text NOT NULL DEFAULT '',
    prompt_version       text NOT NULL,
    context_pack_version text NOT NULL,
    t_ref                timestamptz NOT NULL,
    card                 jsonb NOT NULL,
    n_samples            int NOT NULL,
    sample_dispersion    real,
    valid                boolean NOT NULL,
    echo                 boolean NOT NULL DEFAULT false,
    latency_ms           int,
    created_at           timestamptz NOT NULL
);
CREATE INDEX impact_cards_run_tref_idx ON impact_cards (run_id, t_ref);

CREATE TABLE theta_snapshots (
    run_id         text NOT NULL REFERENCES runs(id),
    version        text NOT NULL,
    parent_version text,
    params         jsonb NOT NULL,
    reason         text NOT NULL,
    metrics        jsonb NOT NULL DEFAULT '{}'::jsonb,
    valid_from     timestamptz NOT NULL,
    created_at     timestamptz NOT NULL,
    PRIMARY KEY (run_id, version)
);

CREATE TABLE predictions (
    id            bigserial PRIMARY KEY,
    run_id        text NOT NULL REFERENCES runs(id),
    card_id       bigint REFERENCES impact_cards(id),
    instrument    text NOT NULL,
    venue         text,
    horizon       text NOT NULL CHECK (horizon IN ('15m', '1h', '4h', '1d', '3d')),
    t_ref         timestamptz NOT NULL,
    model         text NOT NULL CHECK (model IN ('BASE_RW', 'BASE_MOM', 'BASE_PRICE', 'BASE_SENT', 'LLM_RAW', 'M0', 'M1', 'M2', 'ENS')),
    theta_version text,
    p_up real NOT NULL, p_flat real NOT NULL, p_down real NOT NULL,
    mu_z real, q10 real, q50 real, q90 real,
    created_at    timestamptz NOT NULL
);
CREATE INDEX predictions_run_tref_idx ON predictions (run_id, instrument, t_ref);

CREATE TABLE outcomes (
    id           bigserial PRIMARY KEY,
    run_id       text NOT NULL REFERENCES runs(id),
    instrument   text NOT NULL,
    venue        text,
    t_ref        timestamptz NOT NULL,
    horizon      text NOT NULL,
    ret_log      double precision,
    z            double precision,
    gap          double precision,
    pre_z_60m    double precision,
    cls          text CHECK (cls IN ('up', 'flat', 'down')),
    clean_weight real,
    confounders  jsonb NOT NULL DEFAULT '{}'::jsonb,
    resolved_at  timestamptz NOT NULL,
    UNIQUE (run_id, instrument, venue, t_ref, horizon)
);

CREATE TABLE scorecards (
    run_id         text NOT NULL REFERENCES runs(id),
    prediction_id  bigint NOT NULL REFERENCES predictions(id),
    outcome_id     bigint NOT NULL REFERENCES outcomes(id),
    dir_hit        boolean,
    brier          real,
    logloss        real,
    crps           real,
    abs_err_z      real,
    timing_err     text,
    relevance_err  text,
    posthoc_ok     boolean,
    attribution    jsonb NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (prediction_id)
);

CREATE TABLE source_stats (
    id               bigserial PRIMARY KEY,
    run_id           text NOT NULL REFERENCES runs(id),
    source_id        bigint NOT NULL REFERENCES sources(id),
    instrument       text,   -- NULL = all
    event_type       text,
    venue            text,
    n                int NOT NULL DEFAULT 0,
    alpha            real NOT NULL DEFAULT 2,
    beta             real NOT NULL DEFAULT 2,
    trust_mean       real, trust_lcb real, lead_score real, pre_mean real, post_mean real,
    originality      real, echo_delay_med_s real, inflation real,
    class            text,
    provisional      boolean NOT NULL DEFAULT false,
    valid_from       timestamptz NOT NULL
);
CREATE INDEX source_stats_lookup_idx ON source_stats (run_id, source_id, valid_from DESC);

CREATE TABLE latency_stats (
    id                 bigserial PRIMARY KEY,
    run_id             text NOT NULL REFERENCES runs(id),
    group_key          text NOT NULL,
    venue              text,
    instrument         text,
    n                  int NOT NULL DEFAULT 0,
    profile            jsonb NOT NULL DEFAULT '{}'::jsonb,
    peak_lag_min       real,
    half_width_min     real,
    prop_delay_med_min real,
    provisional        boolean NOT NULL DEFAULT false,
    valid_from         timestamptz NOT NULL
);

CREATE TABLE analogues (
    id            bigserial PRIMARY KEY,
    run_id        text NOT NULL REFERENCES runs(id),
    cluster_id    bigint REFERENCES event_clusters(id),
    instrument    text NOT NULL,
    summary_en    text NOT NULL,
    embedding     vector,
    z_by_horizon  jsonb NOT NULL DEFAULT '{}'::jsonb,
    llm_dir       real,
    resolved_at   timestamptz NOT NULL
);

CREATE TABLE model_artifacts (
    id         bigserial PRIMARY KEY,
    run_id     text NOT NULL REFERENCES runs(id),
    kind       text NOT NULL,  -- M1|M2|prefilter|lora|BASE_PRICE|BASE_SENT
    version    text NOT NULL,
    path       text NOT NULL,
    sha256     text NOT NULL DEFAULT '',
    metrics    jsonb NOT NULL DEFAULT '{}'::jsonb,
    status     text NOT NULL DEFAULT 'shadow' CHECK (status IN ('shadow', 'champion', 'retired')),
    valid_from timestamptz NOT NULL,
    created_at timestamptz NOT NULL,
    UNIQUE (run_id, kind, version)
);

CREATE TABLE experiments (
    id           bigserial PRIMARY KEY,
    run_id       text NOT NULL REFERENCES runs(id),
    kind         text NOT NULL,
    champion     text NOT NULL,
    challenger   text NOT NULL,
    started_at   timestamptz NOT NULL,
    ended_at     timestamptz,
    n_clean      int NOT NULL DEFAULT 0,
    metric_delta real,
    p_value      real,
    decision     text
);

CREATE TABLE jobs (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL,
    payload    jsonb NOT NULL DEFAULT '{}'::jsonb,
    status     text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed')),
    run_after  timestamptz NOT NULL,
    attempts   int NOT NULL DEFAULT 0,
    max_attempts int NOT NULL DEFAULT 5,
    locked_by  text,
    locked_at  timestamptz,
    lease_until timestamptz,
    result     jsonb,
    error      text,
    dedup_key  text UNIQUE,
    created_at timestamptz NOT NULL
);
CREATE INDEX jobs_ready_idx ON jobs (kind, run_after) WHERE status = 'queued';

CREATE TABLE feed_health (
    source_id  bigint NOT NULL REFERENCES sources(id),
    ts         timestamptz NOT NULL,
    ok         boolean NOT NULL,
    n_new      int NOT NULL DEFAULT 0,
    latency_ms int,
    error      text,
    PRIMARY KEY (source_id, ts)
);

CREATE TABLE worker_heartbeats (
    host        text NOT NULL,
    ts          timestamptz NOT NULL,
    payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
    boot_report jsonb,
    PRIMARY KEY (host, ts)
);

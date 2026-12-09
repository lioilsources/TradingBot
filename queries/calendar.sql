-- name: UpsertVenue :exec
INSERT INTO venues (id, tz, kind) VALUES ($1, $2, $3)
ON CONFLICT (id) DO UPDATE SET tz = EXCLUDED.tz, kind = EXCLUDED.kind;

-- name: DeleteVenueSessions :exec
DELETE FROM venue_sessions WHERE venue = $1;

-- name: InsertVenueSession :exec
INSERT INTO venue_sessions (venue, dow, open_local, close_local, name) VALUES ($1, $2, $3, $4, $5);

-- name: UpsertVenueHoliday :exec
INSERT INTO venue_holidays (venue, date, kind, note) VALUES ($1, $2, $3, $4)
ON CONFLICT (venue, date) DO UPDATE SET kind = EXCLUDED.kind, note = EXCLUDED.note;

-- name: UpsertEconEvent :exec
INSERT INTO econ_events (ts, country, currency, name, importance, forecast, previous)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (ts, country, name) DO UPDATE SET
    currency = EXCLUDED.currency, importance = EXCLUDED.importance,
    forecast = EXCLUDED.forecast, previous = EXCLUDED.previous;

-- name: UpsertFixing :exec
INSERT INTO fixings (venue, instrument, date, slot, ts, value, currency, unit)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (venue, instrument, date, slot) DO UPDATE SET
    ts = EXCLUDED.ts, value = EXCLUDED.value, currency = EXCLUDED.currency, unit = EXCLUDED.unit;

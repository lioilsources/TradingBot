-- name: InsertHeartbeat :exec
INSERT INTO worker_heartbeats (host, ts, payload, boot_report) VALUES ($1, $2, $3, $4)
ON CONFLICT (host, ts) DO NOTHING;

-- name: LastHeartbeats :many
SELECT DISTINCT ON (host) host, ts, payload FROM worker_heartbeats ORDER BY host, ts DESC;

-- name: PruneHeartbeats :execrows
DELETE FROM worker_heartbeats WHERE ts < $1 AND boot_report IS NULL;

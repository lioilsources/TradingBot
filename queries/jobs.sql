-- name: EnqueueJob :one
INSERT INTO jobs (kind, payload, run_after, max_attempts, dedup_key, created_at)
VALUES ($1, $2, $3, $4, sqlc.narg(dedup_key), $5)
ON CONFLICT (dedup_key) DO NOTHING
RETURNING id;

-- name: LeaseJob :one
-- Picks the oldest ready job of the given kinds; a running job whose lease
-- expired is taken over. FOR UPDATE SKIP LOCKED keeps workers apart.
UPDATE jobs SET status = 'running', locked_by = $1, locked_at = $2,
    lease_until = $3, attempts = attempts + 1
WHERE id = (
    SELECT j.id FROM jobs j
    WHERE j.kind = ANY(sqlc.arg(kinds)::text[])
      AND ((j.status = 'queued' AND j.run_after <= $2)
        OR (j.status = 'running' AND j.lease_until < $2))
    ORDER BY j.run_after
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING *;

-- name: ExtendJobLease :execrows
UPDATE jobs SET lease_until = $3 WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: CompleteJob :execrows
UPDATE jobs SET status = 'done', result = $3, lease_until = NULL
WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: FailJob :execrows
-- Requeues with backoff until max_attempts, then marks failed.
UPDATE jobs SET
    status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
    run_after = $4, error = $3, lease_until = NULL, locked_by = NULL
WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: QueueStats :many
SELECT kind, status, count(*)::bigint AS n, min(run_after)::timestamptz AS oldest
FROM jobs WHERE status IN ('queued', 'running') GROUP BY kind, status;

-- name: CountJobsByDedupPrefix :one
SELECT count(*)::bigint FROM jobs WHERE dedup_key LIKE sqlc.arg(prefix)::text || '%';

-- name: GetJob :one
SELECT * FROM jobs WHERE id = $1;

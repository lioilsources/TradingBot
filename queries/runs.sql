-- name: GetRun :one
SELECT * FROM runs WHERE id = $1;

-- name: InsertRun :exec
INSERT INTO runs (id, kind, clock_start, clock_end, model_alias, model_cutoff_date, config, seed, split, notes, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: InsertModelArtifact :one
INSERT INTO model_artifacts (run_id, kind, version, path, sha256, metrics, status, valid_from, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (run_id, kind, version) DO UPDATE SET metrics = EXCLUDED.metrics, path = EXCLUDED.path, sha256 = EXCLUDED.sha256
RETURNING id;

-- name: LatestArtifact :one
SELECT * FROM model_artifacts WHERE run_id = $1 AND kind = $2 AND valid_from <= $3
ORDER BY valid_from DESC LIMIT 1;

-- name: GetArtifact :one
SELECT * FROM model_artifacts WHERE id = $1;

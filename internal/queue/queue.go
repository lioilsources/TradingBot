// Package queue is the Postgres job queue (FOR UPDATE SKIP LOCKED).
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

// Queue wraps job queries with a clock.
type Queue struct {
	Q     *db.Queries
	Clock clock.Clock
}

// Enqueue adds a job. A non-empty dedupKey makes the call idempotent;
// ok is false when a job with that key already exists.
func (q *Queue) Enqueue(ctx context.Context, kind string, payload any, runAfter time.Time, dedupKey string) (id int64, ok bool, err error) {
	return q.EnqueueMax(ctx, kind, payload, runAfter, dedupKey, 5)
}

// EnqueueMax is Enqueue with an explicit attempt limit.
func (q *Queue) EnqueueMax(ctx context.Context, kind string, payload any, runAfter time.Time, dedupKey string, maxAttempts int32) (id int64, ok bool, err error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return 0, false, fmt.Errorf("marshal payload: %w", err)
	}
	var dk *string
	if dedupKey != "" {
		dk = &dedupKey
	}
	id, err = q.Q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: kind, Payload: b, RunAfter: runAfter, MaxAttempts: maxAttempts, DedupKey: dk, CreatedAt: q.Clock.Now(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("enqueue %s: %w", kind, err)
	}
	return id, true, nil
}

// Lease takes one ready job of the given kinds for lease. Returns nil when idle.
func (q *Queue) Lease(ctx context.Context, worker string, kinds []string, lease time.Duration) (*db.Job, error) {
	now := q.Clock.Now()
	j, err := q.Q.LeaseJob(ctx, db.LeaseJobParams{
		LockedBy: &worker, LockedAt: &now, LeaseUntil: ptr(now.Add(lease)), Kinds: kinds,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lease: %w", err)
	}
	return &j, nil
}

// Extend renews a lease; false means the job was lost (expired and taken).
func (q *Queue) Extend(ctx context.Context, id int64, worker string, lease time.Duration) (bool, error) {
	n, err := q.Q.ExtendJobLease(ctx, db.ExtendJobLeaseParams{ID: id, LockedBy: &worker, LeaseUntil: ptr(q.Clock.Now().Add(lease))})
	return n == 1, err
}

// Complete marks the job done with a result.
func (q *Queue) Complete(ctx context.Context, id int64, worker string, result any) (bool, error) {
	b, err := json.Marshal(result)
	if err != nil {
		return false, fmt.Errorf("marshal result: %w", err)
	}
	n, err := q.Q.CompleteJob(ctx, db.CompleteJobParams{ID: id, LockedBy: &worker, Result: b})
	return n == 1, err
}

// Fail requeues with exponential backoff (1, 2, 4 … min, capped at 1 h).
func (q *Queue) Fail(ctx context.Context, id int64, worker string, attempts int32, msg string) (bool, error) {
	n, err := q.Q.FailJob(ctx, db.FailJobParams{ID: id, LockedBy: &worker, Error: &msg, RunAfter: q.Clock.Now().Add(Backoff(attempts))})
	return n == 1, err
}

// Backoff returns the retry delay after the given attempt count.
func Backoff(attempts int32) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := time.Minute << (attempts - 1)
	if d > time.Hour || d <= 0 {
		return time.Hour
	}
	return d
}

func ptr[T any](v T) *T { return &v }

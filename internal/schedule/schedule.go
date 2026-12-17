// Package schedule decides which periodic jobs are due. It is stateless:
// each period has a dedup key, so enqueueing twice in a period is a no-op.
package schedule

import (
	"fmt"
	"time"
)

// NotebookKinds are the job kinds only the notebook worker takes.
var NotebookKinds = map[string]bool{"score_sentiment": true, "train_base_price": true, "holidays_refresh": true}

// Job is a job to enqueue.
type Job struct {
	Kind     string
	Payload  map[string]any
	RunAfter time.Time
	DedupKey string
}

// Due returns the jobs whose current period has started at now.
func Due(now time.Time) []Job {
	now = now.UTC()
	var out []Job

	// Sentiment scoring every 5 minutes.
	slot := now.Truncate(5 * time.Minute)
	out = append(out, Job{
		Kind: "score_sentiment", RunAfter: slot,
		Payload:  map[string]any{"since": slot.Add(-7 * 24 * time.Hour).Format(time.RFC3339)},
		DedupKey: "score_sentiment:" + slot.Format("2006-01-02T15:04"),
	})

	// BASE_PRICE retraining weekly, Sunday 03:00 UTC (markets closed).
	if wk := weekStart(now); !now.Before(wk) {
		y, w := wk.ISOWeek()
		out = append(out, Job{
			Kind: "train_base_price", RunAfter: wk,
			Payload:  map[string]any{"instruments": []string{"USDJPY", "USDCNH", "XAUUSD", "XAGUSD", "XPTUSD", "XPDUSD"}, "years": 2},
			DedupKey: fmt.Sprintf("train_base_price:%d-W%02d", y, w),
		})
	}

	// Holiday refresh yearly from 1 December for this and next year.
	if now.Month() == time.December {
		out = append(out, Job{
			Kind: "holidays_refresh", RunAfter: time.Date(now.Year(), 12, 1, 0, 0, 0, 0, time.UTC),
			Payload:  map[string]any{"years": []int{now.Year(), now.Year() + 1}},
			DedupKey: fmt.Sprintf("holidays_refresh:%d", now.Year()),
		})
	}
	return out
}

// weekStart is the most recent Sunday 03:00 UTC at or before now.
func weekStart(now time.Time) time.Time {
	d := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, time.UTC)
	d = d.AddDate(0, 0, -int(d.Weekday()))
	if d.After(now) {
		d = d.AddDate(0, 0, -7)
	}
	return d
}

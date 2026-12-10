package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
	"github.com/lioilsources/TradingBot/internal/providers/dukascopy"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

const (
	backfillKind   = "dukascopy_backfill"
	incrementEvery = 10 * time.Minute
	// incrementFloor caps how far back the increment reaches; older gaps
	// are filled by backfill jobs.
	incrementFloor = 72 * time.Hour
	lease          = 10 * time.Minute
)

// backfillPayload is the dukascopy_backfill job payload; dates are
// YYYY-MM-DD (UTC), to is exclusive.
type backfillPayload struct {
	Instrument string `json:"instrument"`
	From       string `json:"from"`
	To         string `json:"to"`
}

type backfillJob struct {
	Payload  backfillPayload
	DedupKey string
}

func latestParams(inst, provider string) db.LatestBarTSParams {
	return db.LatestBarTSParams{Instrument: inst, Provider: provider}
}

// planBackfill returns one job per instrument and calendar month covering
// the last `years` years up to the start of today.
func planBackfill(now time.Time, years int, insts []config.Instrument) []backfillJob {
	end := now.UTC().Truncate(24 * time.Hour)
	start := end.AddDate(-years, 0, 0)
	var jobs []backfillJob
	for _, inst := range insts {
		if providers.Symbol(inst, dukascopy.Provider) == "" {
			continue
		}
		for m := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC); m.Before(end); m = m.AddDate(0, 1, 0) {
			from, to := maxTime(m, start), m.AddDate(0, 1, 0)
			if to.After(end) {
				to = end
			}
			jobs = append(jobs, backfillJob{
				Payload:  backfillPayload{Instrument: inst.ID, From: from.Format(time.DateOnly), To: to.Format(time.DateOnly)},
				DedupKey: fmt.Sprintf("%s:%s:%s", backfillKind, inst.ID, m.Format("2006-01")),
			})
		}
	}
	return jobs
}

func (s *service) enqueueBackfill(ctx context.Context, years int) error {
	n := 0
	for _, j := range planBackfill(s.clk.Now(), years, s.insts) {
		_, ok, err := s.q.EnqueueMax(ctx, backfillKind, j.Payload, s.clk.Now(), j.DedupKey, backfillMaxAttempts)
		if err != nil {
			return err
		}
		if ok {
			n++
		}
	}
	s.log.Info("backfill enqueued", "new_jobs", n, "years", years)
	return nil
}

func (s *service) instrument(id string) (config.Instrument, bool) {
	for _, i := range s.insts {
		if i.ID == id {
			return i, true
		}
	}
	return config.Instrument{}, false
}

// incrementLoop fetches complete hours after the last stored bar up to now-1h.
func (s *service) incrementLoop(ctx context.Context) {
	for {
		now := s.clk.Now()
		to := now.Add(-time.Hour).Truncate(time.Hour)
		for _, inst := range s.insts {
			if providers.Symbol(inst, dukascopy.Provider) == "" {
				continue
			}
			n, err := s.increment(ctx, inst, now, to)
			if err != nil {
				s.log.Warn("dukascopy increment", "instrument", inst.ID, "err", err)
			} else if n > 0 {
				s.log.Info("dukascopy increment", "instrument", inst.ID, "bars", n)
			}
		}
		if s.clk.Sleep(ctx, incrementEvery) != nil {
			return
		}
	}
}

func (s *service) increment(ctx context.Context, inst config.Instrument, now, to time.Time) (int64, error) {
	last, err := s.st.Q.LatestBarTS(ctx, latestParams(inst.ID, dukascopy.Provider))
	if err != nil {
		return 0, fmt.Errorf("latest bar: %w", err)
	}
	from := maxTime(last.Add(time.Minute), now.Add(-incrementFloor).Truncate(time.Hour))
	var total int64
	for h := from.Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
		bars, err := s.duka.Bars(ctx, inst, maxTime(h, from), h.Add(time.Hour))
		if err != nil {
			return total, err
		}
		n, err := providers.UpsertBars(ctx, s.st.Q, bars)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// backfillMaxAttempts: the feed has long spells of 503 and TLS timeouts; a
// failed month resumes cheaply (complete days are skipped), so retry long.
const backfillMaxAttempts = 30

// backfillWorker consumes dukascopy_backfill jobs one at a time.
func (s *service) backfillWorker(ctx context.Context) {
	for {
		j, err := s.q.Lease(ctx, s.host, []string{backfillKind}, lease)
		if err != nil {
			s.log.Error("lease", "err", err)
		}
		if j == nil {
			if s.clk.Sleep(ctx, 30*time.Second) != nil {
				return
			}
			continue
		}
		jctx, cancel := context.WithCancel(ctx)
		go s.keepLease(jctx, cancel, j.ID)
		res, err := s.backfill(jctx, j.Payload)
		lost := jctx.Err() != nil && ctx.Err() == nil
		cancel()
		switch {
		case ctx.Err() != nil:
			return // the lease expires and another worker takes over
		case lost:
			s.log.Warn("backfill lease lost", "job", j.ID)
		case err != nil:
			s.log.Error("backfill", "job", j.ID, "err", err)
			if _, ferr := s.q.Fail(ctx, j.ID, s.host, j.Attempts, err.Error()); ferr != nil {
				s.log.Error("fail job", "job", j.ID, "err", ferr)
			}
		default:
			s.log.Info("backfill done", "job", j.ID, "result", res)
			if _, cerr := s.q.Complete(ctx, j.ID, s.host, res); cerr != nil {
				s.log.Error("complete job", "job", j.ID, "err", cerr)
			}
		}
	}
}

// keepLease extends the job lease every lease/3 and cancels the job when
// the lease is lost.
func (s *service) keepLease(ctx context.Context, cancel context.CancelFunc, id int64) {
	for s.clk.Sleep(ctx, lease/3) == nil {
		ok, err := s.q.Extend(ctx, id, s.host, lease)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("extend lease", "job", id, "err", err)
			continue
		}
		if !ok {
			cancel()
			return
		}
	}
}

type backfillResult struct {
	Days    int   `json:"days"`
	Skipped int   `json:"skipped"`
	Bars    int64 `json:"bars"`
}

// backfill processes a job day by day. A day is written in one upsert, so
// a day with ≥ 80 % of expected bars is treated as done and skipped (cheap
// resume after a lost lease); a rerun rewrites the rest idempotently.
func (s *service) backfill(ctx context.Context, raw []byte) (backfillResult, error) {
	var res backfillResult
	var p backfillPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return res, fmt.Errorf("payload: %w", err)
	}
	inst, ok := s.instrument(p.Instrument)
	if !ok {
		return res, fmt.Errorf("unknown instrument %q", p.Instrument)
	}
	from, err1 := time.Parse(time.DateOnly, p.From)
	to, err2 := time.Parse(time.DateOnly, p.To)
	if err1 != nil || err2 != nil {
		return res, fmt.Errorf("payload dates %q..%q", p.From, p.To)
	}
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		next := d.AddDate(0, 0, 1)
		exp := int64(providers.ExpectedMinutes(inst.Kind, d, next))
		if exp == 0 {
			continue
		}
		have, err := s.st.Q.CountBars(ctx, db.CountBarsParams{Instrument: inst.ID, Provider: dukascopy.Provider, FromTs: d, ToTs: next})
		if err != nil {
			return res, fmt.Errorf("count bars: %w", err)
		}
		// A day is written in one upsert, so any bars in a day the increment
		// no longer touches mean the day is complete (sparse Pt/Pd never
		// reach 80 % and would otherwise be downloaded again on every retry).
		if have*10 >= exp*8 || (have > 0 && next.Before(s.clk.Now().Add(-2*incrementFloor))) {
			res.Skipped++
			continue
		}
		bars, err := s.duka.Bars(ctx, inst, d, next)
		if err != nil {
			return res, fmt.Errorf("%s %s: %w", inst.ID, d.Format(time.DateOnly), err)
		}
		n, err := providers.UpsertBars(ctx, s.st.Q, bars)
		if err != nil {
			return res, err
		}
		res.Days++
		res.Bars += n
	}
	return res, nil
}

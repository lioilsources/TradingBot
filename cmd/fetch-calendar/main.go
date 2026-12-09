// Command fetch-calendar keeps the calendar tables current (plan ch. 4, 5.3):
// venues/sessions/holiday overrides from config, the ForexFactory weekly
// economic calendar, and daily fixings (PBoC central parity, SGE benchmark,
// optionally LBMA). Each source fails independently; errors are logged.
package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/sessions"
	"github.com/lioilsources/TradingBot/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fetch-calendar", "err", err)
		os.Exit(1)
	}
}

type svc struct {
	env  config.Env
	st   *store.Store
	clk  clock.Clock
	log  *slog.Logger
	http *http.Client
	cal  *sessions.Calendar
	fix  fixingTimes

	nextSync time.Time
	ff       ffState
	daily    []*daily
}

func run(log *slog.Logger) error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := store.Migrate(env.DatabaseURL); err != nil {
		return err
	}
	st, err := store.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	s := &svc{env: env, st: st, clk: clock.System{}, log: log, http: &http.Client{Timeout: 30 * time.Second}}
	if err := s.reload(); err != nil {
		return err
	}
	if err := s.setupDaily(os.Getenv("LBMA_JSON") == "1"); err != nil {
		return err
	}
	s.backfill(ctx)
	for {
		s.tick(ctx)
		if err := s.clk.Sleep(ctx, time.Minute); err != nil {
			return nil
		}
	}
}

// reload reads venues.yaml and holidays_override.yaml.
func (s *svc) reload() error {
	cal, err := sessions.Load(s.env.ConfigDir)
	if err != nil {
		return err
	}
	vs, err := config.Venues(s.env.ConfigDir)
	if err != nil {
		return err
	}
	s.cal, s.fix = cal, newFixingTimes(vs)
	return nil
}

func (s *svc) tick(ctx context.Context) {
	now := s.clk.Now()
	if !now.Before(s.nextSync) {
		if err := s.reload(); err != nil {
			s.log.Error("reload config", "err", err)
		}
		if err := s.syncConfig(ctx); err != nil {
			s.log.Error("sync config", "err", err)
		}
		s.nextSync = now.Add(24 * time.Hour)
	}
	s.pollFF(ctx, now)
	for _, d := range s.daily {
		d.tick(ctx, now, s.log)
	}
}

// get fetches url with method (GET/POST) and returns the body (≤ 8 MiB).
func (s *svc) get(ctx context.Context, method, url string, hdr http.Header) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("request %s: %w", url, err)
	}
	req.Header.Set("User-Agent", s.env.UserAgent)
	req.Header.Set("Accept", "application/json")
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp, nil, fmt.Errorf("read %s: %w", url, err)
	}
	return resp, b, nil
}

func hash(b []byte) [32]byte { return sha256.Sum256(b) }

// daily runs a job once per local trading day between at and until,
// retrying every retry until run reports done.
type daily struct {
	name       string
	loc        *time.Location
	at, until  int // minutes after local midnight
	retry      time.Duration
	tradingDay func(day time.Time) bool
	run        func(ctx context.Context, day time.Time) (done bool, err error)

	doneDay string
	nextTry time.Time
}

func (d *daily) tick(ctx context.Context, now time.Time, log *slog.Logger) {
	l := now.In(d.loc)
	day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, d.loc)
	key := day.Format("2006-01-02")
	min := l.Hour()*60 + l.Minute()
	if key == d.doneDay || min < d.at || min >= d.until || now.Before(d.nextTry) {
		return
	}
	if d.tradingDay != nil && !d.tradingDay(day) {
		d.doneDay = key
		return
	}
	done, err := d.run(ctx, day)
	if err != nil {
		log.Error("daily job", "job", d.name, "day", key, "err", err)
	}
	if done {
		d.doneDay = key
		log.Info("daily job done", "job", d.name, "day", key)
		return
	}
	d.nextTry = now.Add(d.retry)
}

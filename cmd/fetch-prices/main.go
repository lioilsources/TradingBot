// Command fetch-prices stores 1-minute bars in price_bars (plan ch. 5.2):
// Dukascopy hourly increment and backfill jobs (source of truth for labels),
// gold-api snapshots for metals, OANDA practice candles when OANDA_TOKEN is
// set, and Twelve Data FX as a fallback when only TWELVEDATA_KEY is set.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
	"github.com/lioilsources/TradingBot/internal/providers/dukascopy"
	"github.com/lioilsources/TradingBot/internal/providers/goldapi"
	"github.com/lioilsources/TradingBot/internal/providers/oanda"
	"github.com/lioilsources/TradingBot/internal/providers/twelvedata"
	"github.com/lioilsources/TradingBot/internal/queue"
	"github.com/lioilsources/TradingBot/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	years := flag.Int("backfill-years", 0, "enqueue Dukascopy backfill jobs for this many years on startup")
	flag.Parse()
	if err := run(log, *years); err != nil {
		log.Error("fetch-prices", "err", err)
		os.Exit(1)
	}
}

type service struct {
	st    *store.Store
	q     *queue.Queue
	clk   clock.Clock
	log   *slog.Logger
	insts []config.Instrument
	duka  *dukascopy.Client
	host  string
}

func run(log *slog.Logger, years int) error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	insts, err := config.Instruments(env.ConfigDir)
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
	clk := clock.System{}
	host, _ := os.Hostname()
	s := &service{
		st: st, q: &queue.Queue{Q: st.Q, Clock: clk}, clk: clk, log: log, insts: insts,
		duka: dukascopy.New(clk, env.UserAgent, log), host: "fetch-prices@" + host,
	}
	if years > 0 {
		if err := s.enqueueBackfill(ctx, years); err != nil {
			return err
		}
	}

	var wg sync.WaitGroup
	start := func(name string, f func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Info("loop start", "loop", name)
			f(ctx)
		}()
	}
	start("dukascopy_increment", s.incrementLoop)
	start("dukascopy_backfill", s.backfillWorker)
	start("goldapi", func(ctx context.Context) {
		s.pollLoop(ctx, goldapi.New(clk, env.UserAgent), time.Minute, 0)
	})
	if c := oanda.New(env.OandaToken, env.UserAgent); c != nil {
		start("oanda", func(ctx context.Context) { s.pollLoop(ctx, c, time.Minute, 6*time.Hour) })
	} else if c := twelvedata.New(clk, os.Getenv("TWELVEDATA_KEY")); c != nil {
		// 2 FX pairs every 4 min stays within 8 credits/min and 800/day.
		start("twelvedata", func(ctx context.Context) { s.pollLoop(ctx, c, 4*time.Minute, 15*time.Minute) })
	}
	wg.Wait()
	return nil
}

// pollLoop asks a live provider for bars after the latest stored one (at
// most lookback back; 0 means snapshot) while the 24x5 market is open.
func (s *service) pollLoop(ctx context.Context, p providers.PriceProvider, every time.Duration, lookback time.Duration) {
	for {
		now := s.clk.Now()
		for _, inst := range s.insts {
			if providers.Symbol(inst, p.Name()) == "" || !providers.MarketOpen(inst.Kind, now) {
				continue
			}
			from := now.Add(-lookback)
			if lookback > 0 {
				last, err := s.st.Q.LatestBarTS(ctx, latestParams(inst.ID, p.Name()))
				if err != nil {
					s.log.Error("latest bar", "provider", p.Name(), "instrument", inst.ID, "err", err)
					continue
				}
				from = maxTime(from, last.Add(time.Minute))
			}
			bars, err := p.Bars(ctx, inst, from, now.Truncate(time.Minute))
			if err == nil {
				_, err = providers.UpsertBars(ctx, s.st.Q, bars)
			}
			if err != nil {
				s.log.Warn("poll", "provider", p.Name(), "instrument", inst.ID, "err", err)
			}
		}
		if s.clk.Sleep(ctx, every) != nil {
			return
		}
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

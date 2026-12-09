// Command fetch-news polls news feeds, AKShare lines and GDELT, and fills
// article full text (plan ch. 3, 5.1, 7 steps 1–3).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/feeds"
	"github.com/lioilsources/TradingBot/internal/feeds/akshare"
	"github.com/lioilsources/TradingBot/internal/feeds/fulltext"
	"github.com/lioilsources/TradingBot/internal/feeds/gdelt"
	"github.com/lioilsources/TradingBot/internal/feeds/rss"
	"github.com/lioilsources/TradingBot/internal/store"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("fetch-news", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	clk, err := clock.FromEnv(os.Getenv("CLOCK_MODE"))
	if err != nil {
		return err
	}
	contam, err := feeds.ContaminationFromEnv()
	if err != nil {
		return err
	}
	sf, err := config.Sources(env.ConfigDir)
	if err != nil {
		return err
	}
	if err := store.Migrate(env.DatabaseURL); err != nil {
		return err
	}
	st, err := store.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	srcs, err := upsertSources(ctx, st.Q, sf.Sources)
	if err != nil {
		return err
	}
	httpc := &http.Client{Timeout: 30 * time.Second}
	// AKShare scrapes upstream on a cache miss; cls alone can take > 30 s.
	akHTTP := &http.Client{Timeout: 90 * time.Second}

	var wg sync.WaitGroup
	start := func(name string, fn func(context.Context) error) {
		wg.Go(func() {
			if err := fn(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("task stopped", "task", name, "err", err)
			}
		})
	}
	var nRSS, nAk int
	for _, s := range srcs {
		switch s.FetchKind {
		case "rss":
			p := &rss.Poller{Src: s, Store: st.Q, Clock: clk, HTTP: httpc, UA: env.UserAgent, Contam: contam, Log: log}
			start("rss:"+s.Name, p.Run)
			nRSS++
		case "akshare":
			p := &akshare.Poller{Src: s, BaseURL: env.AkshareURL, Store: st.Q, Clock: clk, HTTP: akHTTP, Contam: contam, Log: log}
			start("akshare:"+s.Name, p.Run)
			nAk++
		}
	}
	if len(sf.Gdelt) > 0 {
		g := &gdelt.Client{Queries: sf.Gdelt, Store: st.Q, Clock: clk, HTTP: &http.Client{Timeout: 60 * time.Second}, UA: env.UserAgent, Contam: contam, Log: log}
		start("gdelt", g.Run)
	}
	pool := &fulltext.Pool{Store: st.Q, Clock: clk, HTTP: httpc, UA: env.UserAgent,
		Workers: config.GetenvInt("FULLTEXT_WORKERS", 3), Log: log}
	start("fulltext", pool.Run)

	log.Info("fetch-news started", "rss", nRSS, "akshare", nAk, "gdelt_queries", len(sf.Gdelt), "fulltext_workers", pool.Workers)
	wg.Wait()
	return ctx.Err()
}

// upsertSources writes sources.yaml to the DB and returns the enabled
// rss/akshare rows (with their stored cache validators).
func upsertSources(ctx context.Context, q *db.Queries, cfg []config.Source) ([]db.Source, error) {
	var out []db.Source
	for _, s := range cfg {
		if s.FetchKind == "" {
			s.FetchKind = "rss"
		}
		if s.FetchKind == "akshare" && !strings.HasPrefix(s.URL, akshare.Prefix) {
			return nil, fmt.Errorf("source %s: akshare url must start with %q", s.Name, akshare.Prefix)
		}
		_, err := q.UpsertSource(ctx, db.UpsertSourceParams{
			Name: s.Name, Url: s.URL, Kind: s.Kind, Country: s.Country, City: s.City, Tz: s.TZ,
			Lang: s.Lang, Tier: s.Tier, PollIntervalS: int32(s.PollIntervalS), Paywalled: s.Paywalled,
			LicenseNote: s.LicenseNote, Enabled: s.IsEnabled(), DiscoveredVia: "config",
			GroupKey: s.GroupKey(), FetchKind: s.FetchKind,
		})
		if err != nil {
			return nil, fmt.Errorf("upsert source %s: %w", s.Name, err)
		}
		if !s.IsEnabled() || (s.FetchKind != "rss" && s.FetchKind != "akshare") {
			continue
		}
		row, err := q.GetSourceByName(ctx, s.Name)
		if err != nil {
			return nil, fmt.Errorf("load source %s: %w", s.Name, err)
		}
		out = append(out, row)
	}
	return out, nil
}

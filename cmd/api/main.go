// Command api serves the REST API for workers and dashboards (docs/API.md).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lioilsources/TradingBot/internal/api"
	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/queue"
	"github.com/lioilsources/TradingBot/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("api", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	if env.WorkerToken == "" || env.AdminToken == "" {
		return errors.New("WORKER_TOKEN and ADMIN_TOKEN must be set")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	clk := clock.System{}
	cals := map[string]string{}
	if vs, err := config.Venues(env.ConfigDir); err == nil {
		for _, v := range vs {
			cals[v.ID] = v.Calendar
		}
	} else {
		log.Warn("venues config", "err", err)
	}
	srv := &api.Server{
		Store: st, Queue: &queue.Queue{Q: st.Q, Clock: clk}, Clock: clk,
		AdminToken: env.AdminToken, WorkerToken: env.WorkerToken,
		ArtifactDir: getenv("ARTIFACT_DIR", "/data/artifacts"), Log: log, Calendars: cals,
	}
	hs := &http.Server{Addr: env.APIAddr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("api listening", "addr", env.APIAddr)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

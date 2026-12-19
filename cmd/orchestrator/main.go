// Command orchestrator enqueues periodic jobs and evaluates operational alerts.
// Outcome resolution joins in F2.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lioilsources/TradingBot/internal/alerts"
	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/queue"
	"github.com/lioilsources/TradingBot/internal/schedule"
	"github.com/lioilsources/TradingBot/internal/spark"
	"github.com/lioilsources/TradingBot/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("orchestrator", "err", err)
		os.Exit(1)
	}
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
	clk := clock.System{}
	o := &orch{
		st: st, q: &queue.Queue{Q: st.Q, Clock: clk}, clk: clk, log: log,
		hosts:    splitList(os.Getenv("TB_EXPECTED_HOSTS")),
		notifier: &alerts.Notifier{URL: env.AlertURL, TelegramToken: env.TelegramToken, TelegramChatID: env.TelegramChatID, Repeat: 2 * time.Hour},
		started:  clk.Now(),
		kinds:    map[string]string{},
	}
	if u := os.Getenv("SPARK_BROKER"); u != "" {
		o.broker = &spark.Broker{URL: u, Token: os.Getenv("SPARK_BROKER_TOKEN")}
		o.batch = spark.Batch{
			Dir:         config.Getenv("TB_SPARK_DIR", "~/Code/TradingBot"),
			Service:     config.Getenv("TB_SPARK_SERVICE", "tts"),
			Priority:    config.GetenvInt("TB_SPARK_PRIORITY", 10),
			EstimateMin: 30,
			MaxMinutes:  50,
		}
	}
	if ins, err := config.Instruments(env.ConfigDir); err == nil {
		for _, i := range ins {
			o.kinds[i.ID] = i.Kind
		}
	} else {
		log.Warn("instruments config", "err", err)
	}
	for {
		o.tick(ctx)
		if err := clk.Sleep(ctx, time.Minute); err != nil {
			return nil
		}
	}
}

type orch struct {
	st       *store.Store
	q        *queue.Queue
	clk      clock.Clock
	log      *slog.Logger
	hosts    []string
	notifier *alerts.Notifier
	started  time.Time
	kinds    map[string]string // instrument -> config kind
	broker   *spark.Broker     // nil = no SPARK batches
	batch    spark.Batch
}

func (o *orch) tick(ctx context.Context) {
	now := o.clk.Now()
	for _, j := range schedule.Due(now) {
		if id, ok, err := o.q.Enqueue(ctx, j.Kind, j.Payload, j.RunAfter, j.DedupKey); err != nil {
			o.log.Error("enqueue", "kind", j.Kind, "err", err)
		} else if ok {
			o.log.Info("enqueued", "kind", j.Kind, "id", id)
		}
	}
	in, err := o.inputs(ctx, now)
	if err != nil {
		o.log.Error("alert inputs", "err", err)
		return
	}
	for _, msg := range o.notifier.Filter(now, alerts.Evaluate(in)) {
		o.log.Warn("alert", "msg", msg)
		if err := o.notifier.Send(ctx, msg); err != nil {
			o.log.Error("alert send", "err", err)
		}
	}
	if o.broker != nil && now.Minute() == 7 {
		o.sparkBatch(ctx, now)
	}
	if now.Minute() == 0 {
		if n, err := o.st.Q.PruneHeartbeats(ctx, now.Add(-30*24*time.Hour)); err != nil {
			o.log.Error("prune heartbeats", "err", err)
		} else if n > 0 {
			o.log.Info("pruned heartbeats", "n", n)
		}
	}
}

func (o *orch) inputs(ctx context.Context, now time.Time) (alerts.Inputs, error) {
	in := alerts.Inputs{Now: now, StartedAt: o.started, ExpectedHosts: o.hosts}
	hb, err := o.st.Q.LastHeartbeats(ctx)
	if err != nil {
		return in, err
	}
	for _, h := range hb {
		in.Heartbeats = append(in.Heartbeats, alerts.Heartbeat{Host: h.Host, Ts: h.Ts})
	}
	fh, err := o.st.Q.FeedHealthSummary(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return in, err
	}
	for _, f := range fh {
		in.Feeds = append(in.Feeds, alerts.Feed{Name: f.Name, PollIntervalS: int(f.PollIntervalS), LastOK: store.NilIfEpoch(f.LastOk)})
	}
	qs, err := o.st.Q.QueueStats(ctx)
	if err != nil {
		return in, err
	}
	// A kind with a running job is being worked through (e.g. 150 sequential
	// backfill months); only kinds nobody picks up count as stuck.
	running := map[string]bool{}
	for _, s := range qs {
		if s.Status == "running" {
			running[s.Kind] = true
		}
	}
	for _, s := range qs {
		// Notebook jobs are expected to wait while no notebook is configured.
		if len(o.hosts) == 0 && schedule.NotebookKinds[s.Kind] {
			continue
		}
		if s.Status == "queued" && !running[s.Kind] && (in.OldestQueued == nil || s.Oldest.Before(*in.OldestQueued)) {
			in.OldestQueued, in.OldestQueuedKind = &s.Oldest, s.Kind
		}
	}
	in.Prices, err = o.livePrices(ctx, now)
	return in, err
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// sparkBatch asks spark-broker to run the notebook worker once when notebook
// jobs are waiting. The broker decides when; one batch at a time.
func (o *orch) sparkBatch(ctx context.Context, now time.Time) {
	qs, err := o.st.Q.QueueStats(ctx)
	if err != nil {
		o.log.Error("spark batch: queue stats", "err", err)
		return
	}
	waiting := 0
	for _, s := range qs {
		if s.Status == "queued" && schedule.NotebookKinds[s.Kind] && !s.Oldest.After(now) {
			waiting += int(s.N)
		}
	}
	if waiting == 0 {
		return
	}
	j, ok, err := o.broker.EnsureBatch(ctx, o.batch, fmt.Sprintf("tradingbot: worker (%d úloh)", waiting))
	switch {
	case err != nil:
		o.log.Error("spark batch", "err", err)
	case ok:
		o.log.Info("spark batch submitted", "id", j.ID, "waiting", waiting)
	default:
		o.log.Info("spark batch already active", "id", j.ID, "state", j.State)
	}
}

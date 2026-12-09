package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/queue"
	"github.com/lioilsources/TradingBot/internal/store"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

func init() {
	register("migrate", "apply database migrations", cmdMigrate)
	register("jobs add", "<kind> [json-payload]: enqueue a job now", cmdJobsAdd)
	register("jobs", "show queue state", cmdJobs)
	register("feeds", "feed health over the last 24 h (-since 168h)", cmdFeeds)
	register("audit times", "sample 100 articles to CSV for the published_at audit (F0)", cmdAuditTimes)
	register("status", "queue, heartbeats and feeds in one view", cmdStatus)
}

func open(ctx context.Context) (*store.Store, config.Env, error) {
	env, err := config.LoadEnv()
	if err != nil {
		return nil, env, err
	}
	st, err := store.Open(ctx, env.DatabaseURL)
	return st, env, err
}

func cmdMigrate(_ context.Context, _ []string) error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	if err := store.Migrate(env.DatabaseURL); err != nil {
		return err
	}
	fmt.Println("migrations applied")
	return nil
}

func cmdJobsAdd(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: tb jobs add <kind> [json]")
	}
	payload := json.RawMessage("{}")
	if len(args) > 1 {
		if !json.Valid([]byte(args[1])) {
			return fmt.Errorf("payload is not valid JSON")
		}
		payload = json.RawMessage(args[1])
	}
	st, _, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	clk := clock.System{}
	q := &queue.Queue{Q: st.Q, Clock: clk}
	id, _, err := q.Enqueue(ctx, args[0], payload, clk.Now(), "")
	if err != nil {
		return err
	}
	fmt.Println("job", id)
	return nil
}

func cmdJobs(ctx context.Context, _ []string) error {
	st, _, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.Q.QueueStats(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tSTATUS\tN\tOLDEST")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", r.Kind, r.Status, r.N, fmtTime(&r.Oldest))
	}
	return tw.Flush()
}

func cmdFeeds(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("feeds", flag.ContinueOnError)
	since := fs.Duration("since", 24*time.Hour, "window")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, _, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.Q.FeedHealthSummary(ctx, clock.System{}.Now().Add(-*since))
	if err != nil {
		return err
	}
	printFeeds(rows)
	return nil
}

func printFeeds(rows []db.FeedHealthSummaryRow) {
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tPOLLS\tOK%\tLAST OK")
	healthy := 0
	for _, r := range rows {
		pct := 0.0
		if r.Polls > 0 {
			pct = 100 * float64(r.OkPolls) / float64(r.Polls)
		}
		if pct >= 95 {
			healthy++
		}
		fmt.Fprintf(tw, "%s\t%d\t%.1f\t%s\n", r.Name, r.Polls, pct, fmtTime(store.NilIfEpoch(r.LastOk)))
	}
	_ = tw.Flush()
	if len(rows) > 0 {
		fmt.Printf("healthy feeds (≥95 %% OK polls): %d/%d = %.1f %% (F0 target ≥ 95 %%)\n", healthy, len(rows), 100*float64(healthy)/float64(len(rows)))
	}
}

func cmdAuditTimes(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	n := fs.Int("n", 100, "sample size")
	since := fs.Duration("since", 7*24*time.Hour, "window")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, _, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.Q.SampleArticlesForAudit(ctx, db.SampleArticlesForAuditParams{FirstSeenAt: clock.System{}.Now().Add(-*since), Limit: int32(*n)})
	if err != nil {
		return err
	}
	w := csv.NewWriter(os.Stdout)
	_ = w.Write([]string{"id", "source", "url", "title", "published_at", "precision", "first_seen_at", "true_published_at", "mismatch"})
	for _, r := range rows {
		_ = w.Write([]string{fmt.Sprint(r.ID), r.Source, r.Url, r.Title, fmtTime(r.PublishedAt), r.PublishedPrecision, r.FirstSeenAt.Format(time.RFC3339), "", ""})
	}
	w.Flush()
	fmt.Fprintln(os.Stderr, "fill true_published_at from the page; mismatch = |diff| > 5 min. F0 target: < 5 % mismatches.")
	return w.Error()
}

func cmdStatus(ctx context.Context, args []string) error {
	if err := cmdJobs(ctx, nil); err != nil {
		return err
	}
	st, _, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	hb, err := st.Q.LastHeartbeats(ctx)
	if err != nil {
		return err
	}
	fmt.Println()
	for _, h := range hb {
		fmt.Printf("heartbeat %-12s %s (%s ago)\n", h.Host, h.Ts.Format(time.RFC3339), clock.System{}.Now().Sub(h.Ts).Round(time.Second))
	}
	fmt.Println()
	return cmdFeeds(ctx, args)
}

func fmtTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

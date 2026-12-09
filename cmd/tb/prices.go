package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/config"
	"github.com/lioilsources/TradingBot/internal/providers"
	"github.com/lioilsources/TradingBot/internal/store/db"
)

func init() {
	register("coverage", "bar coverage in open hours per instrument (F0: ≥ 99 % over 7 days; minutes, or hours for coverage: hourly)", cmdCoverage)
}

func cmdCoverage(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("coverage", flag.ContinueOnError)
	days := fs.Int("days", 7, "window in days, ending at the last complete Dukascopy hour")
	provider := fs.String("provider", "dukascopy", "provider")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, env, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	ins, err := config.Instruments(env.ConfigDir)
	if err != nil {
		return err
	}
	// Dukascopy publishes with ~1 h delay: end two hours back.
	to := clock.System{}.Now().Truncate(time.Hour).Add(-2 * time.Hour)
	from := to.AddDate(0, 0, -*days)
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "INSTRUMENT\tMEASURE\tGOT\tEXPECTED\tCOVERAGE\tF0")
	for _, in := range ins {
		if in.Kind != "fx" && in.Kind != "metal" {
			continue
		}
		rows, err := st.Q.CountBarsPerHour(ctx, db.CountBarsPerHourParams{Instrument: in.ID, Provider: *provider, FromTs: from, ToTs: to})
		if err != nil {
			return err
		}
		per := map[time.Time]int64{}
		for _, r := range rows {
			per[r.Hour.UTC()] = r.N
		}
		measure, got, exp := "minute", int64(0), int64(0)
		if in.Coverage == "hourly" {
			measure = "hourly"
			got, exp = providers.HourCoverage(in.Kind, per, from, to)
		} else {
			got, exp = providers.Coverage(in.Kind, per, from, to)
		}
		pct := 0.0
		if exp > 0 {
			pct = 100 * float64(got) / float64(exp)
		}
		ok := "no"
		if exp > 0 && pct >= 99 {
			ok = "ok"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%.2f %%\t%s\n", in.ID, measure, got, exp, pct, ok)
	}
	fmt.Fprintf(tw, "window %s – %s\n", from.Format(time.RFC3339), to.Format(time.RFC3339))
	return tw.Flush()
}


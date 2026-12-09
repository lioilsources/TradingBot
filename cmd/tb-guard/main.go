// Command tb-guard is one tick of the notebook watchdog (plan ch. 18), run by
// tb-guard.timer every minute as root. All decisions live in notebook.Decide.
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
	"github.com/lioilsources/TradingBot/internal/notebook"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	g := notebook.Guard{
		Env:    notebook.LoadEnv(),
		Runner: notebook.ExecRunner{},
		Clock:  clock.System{},
		Log:    log,
	}
	if err := g.Tick(ctx); err != nil {
		log.Error("tb-guard tick failed", "err", err)
		os.Exit(1)
	}
}

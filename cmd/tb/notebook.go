package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/lioilsources/TradingBot/internal/notebook"
)

func init() {
	register("notebook install", "install systemd units and drop-ins on the notebook (root; -dry-run)", cmdNotebookInstall)
	register("notebook wake", "<mac> [broadcast]: Wake-on-LAN the notebook (run from JODA)", cmdNotebookWake)
	register("doctor notebook", "check every notebook hardening point (plan ch. 18)", cmdDoctorNotebook)
	register("doctor gpu", "fail when the NVIDIA GPU is not usable (ExecStartPre)", cmdDoctorGPU)
}

func cmdNotebookInstall(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("notebook install", flag.ContinueOnError)
	o := notebook.InstallOptions{}
	fs.BoolVar(&o.DryRun, "dry-run", false, "print actions only")
	fs.StringVar(&o.User, "user", "", "worker user (default tradingbot)")
	fs.StringVar(&o.RepoDir, "repo", "", "repo checkout (default /opt/tradingbot)")
	fs.StringVar(&o.BinDir, "bin", "", "dir with built tb and tb-guard")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return notebook.Install(ctx, o)
}

func cmdNotebookWake(_ context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: tb notebook wake <mac> [broadcast]")
	}
	bc := ""
	if len(args) > 1 {
		bc = args[1]
	}
	return notebook.Wake(args[0], bc)
}

func cmdDoctorNotebook(ctx context.Context, _ []string) error {
	rep, err := notebook.Doctor(ctx, notebook.DoctorOptions{})
	if err != nil {
		return err
	}
	rep.Print(os.Stdout)
	if !rep.OK() {
		return fmt.Errorf("doctor: %+v", rep.Summary())
	}
	return nil
}

func cmdDoctorGPU(ctx context.Context, _ []string) error { return notebook.DoctorGPU(ctx) }

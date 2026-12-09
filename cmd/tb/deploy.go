package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/lioilsources/TradingBot/internal/clock"
)

func init() {
	register("deploy", "build linux binaries, rsync to the NAS and docker compose up (-host or TB_DEPLOY_HOST)", cmdDeploy)
}

// deployServices are the Go binaries shipped to the NAS.
var deployServices = []string{"api", "orchestrator", "fetch-news", "fetch-prices", "fetch-calendar", "tb"}

// cmdDeploy runs from the repo root on the dev Mac. The remote layout is described in
// deploy/docker-compose.yml; .env on the host is never touched.
func cmdDeploy(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	host := fs.String("host", os.Getenv("TB_DEPLOY_HOST"), "ssh host alias of the NAS")
	dir := fs.String("dir", "deploy/TradingBot", "target directory, relative to the remote home")
	arch := fs.String("arch", "amd64", "GOARCH of the NAS")
	noUp := fs.Bool("no-up", false, "only sync files, do not run docker compose")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *host == "" {
		return errors.New("set -host or TB_DEPLOY_HOST")
	}
	if _, err := os.Stat("deploy/docker-compose.yml"); err != nil {
		return fmt.Errorf("run from the repo root: %w", err)
	}

	out := filepath.Join("run", "deploy", "bin")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", out, err)
	}
	pkgs := make([]string, 0, len(deployServices))
	for _, s := range deployServices {
		pkgs = append(pkgs, "./cmd/"+s)
	}
	build := exec.CommandContext(ctx, "go", append([]string{"build", "-trimpath", "-tags", "timetzdata",
		"-ldflags=-s -w", "-o", out + "/"}, pkgs...)...)
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+*arch, "CGO_ENABLED=0")
	if err := run(build); err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	remote := *host + ":" + *dir + "/"
	if err := run(exec.CommandContext(ctx, "ssh", *host, "mkdir -p "+*dir+"/py")); err != nil {
		return fmt.Errorf("mkdir remote: %w", err)
	}
	syncs := [][]string{
		{"--delete", out + "/", remote + "bin/"},
		{"--delete", "config/", remote + "config/"},
		{"--delete", "--exclude", "__pycache__", "py/akshare_sidecar/", remote + "py/akshare_sidecar/"},
		{"deploy/docker-compose.yml", remote + "compose.yml"},
		{".env.example", remote + ".env.example"},
	}
	for _, s := range syncs {
		if err := run(exec.CommandContext(ctx, "rsync", append([]string{"-az"}, s...)...)); err != nil {
			return fmt.Errorf("rsync %s: %w", s[len(s)-2], err)
		}
	}
	if *noUp {
		return nil
	}

	// bin/ is a bind mount: compose sees no config change, so restart the Go
	// services to pick up the new binaries.
	up := "cd " + *dir + " && test -f .env && docker compose up -d --build --remove-orphans" +
		" && docker compose restart " + strings.Join(goServices(), " ") + " && docker compose ps"
	if err := run(exec.CommandContext(ctx, "ssh", *host, up)); err != nil {
		return fmt.Errorf("compose up (is .env present?): %w", err)
	}
	return logDeployEvent(ctx, *host)
}

// goServices are the long-running compose services backed by bin/ (not the tb CLI).
func goServices() []string {
	var out []string
	for _, s := range deployServices {
		if s != "tb" {
			out = append(out, s)
		}
	}
	return out
}

// logDeployEvent appends one line to ~/deploy/events.jsonl on the host.
func logDeployEvent(ctx context.Context, host string) error {
	who := "unknown"
	if u, err := user.Current(); err == nil {
		h, _ := os.Hostname()
		who = u.Username + "@" + strings.SplitN(h, ".", 2)[0]
	}
	line, err := json.Marshal(map[string]string{
		"ts": clock.System{}.Now().Format("2006-01-02T15:04:05Z"), "who": who, "repo": "TradingBot", "action": "deploy",
	})
	if err != nil {
		return fmt.Errorf("event: %w", err)
	}
	cmd := exec.CommandContext(ctx, "ssh", host, "cat >> deploy/events.jsonl")
	cmd.Stdin = strings.NewReader(string(line) + "\n")
	if err := run(cmd); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

func run(c *exec.Cmd) error {
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}

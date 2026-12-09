// Package notebook keeps the Linux Mint notebook worker running 24/7 (plan
// ch. 18): `tb notebook install`, `tb doctor notebook|gpu`, `tb notebook wake`
// and the decision logic of tb-guard.
package notebook

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Runner is the host boundary: commands and file reads. Tests fake it.
type Runner interface {
	// Run executes name with args and returns stdout. A non-zero exit returns
	// the captured stdout together with an error (systemctl is-enabled etc.
	// report useful output with exit 1).
	Run(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error)
	ReadFile(path string) ([]byte, error)
	Glob(pattern string) ([]string, error)
}

// DefaultTimeout bounds every command unless a caller passes its own.
const DefaultTimeout = 15 * time.Second

// ExecRunner runs real commands on the host.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_PAGER=", "SYSTEMD_COLORS=0")
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), fmt.Errorf("%s: timeout after %s", name, timeout)
	}
	if err != nil {
		return out.String(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func (ExecRunner) ReadFile(path string) ([]byte, error)  { return os.ReadFile(path) }
func (ExecRunner) Glob(pattern string) ([]string, error) { return filepath.Glob(pattern) }

// kv parses KEY=VALUE lines (systemctl show, timedatectl show, env files).
func kv(s string) map[string]string {
	m := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return m
}

// Env is the notebook configuration shared by tb-guard and the doctor.
type Env struct {
	APIURL   string // TB_API_URL
	Token    string // WORKER_TOKEN
	Host     string // TB_HOST, default hostname
	StateDir string // TB_STATE_DIR, default /run/tradingbot (flags, status.json)
	VarDir   string // TB_VAR_DIR, default /var/lib/tradingbot (guard state)
	Gateway  string // TB_GATEWAY, default: default route
}

// WorkerEnvPath is where install puts worker.env.
const WorkerEnvPath = "/etc/tradingbot/worker.env"

// LoadEnv reads the process environment; values missing there are taken from
// /etc/tradingbot/worker.env when it is readable.
func LoadEnv() Env {
	file := map[string]string{}
	if b, err := os.ReadFile(WorkerEnvPath); err == nil {
		file = kv(string(b))
	}
	get := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		if v := file[k]; v != "" {
			return v
		}
		return def
	}
	host, _ := os.Hostname()
	return Env{
		APIURL:   strings.TrimRight(get("TB_API_URL", ""), "/"),
		Token:    get("WORKER_TOKEN", ""),
		Host:     get("TB_HOST", host),
		StateDir: get("TB_STATE_DIR", "/run/tradingbot"),
		VarDir:   get("TB_VAR_DIR", "/var/lib/tradingbot"),
		Gateway:  get("TB_GATEWAY", ""),
	}
}

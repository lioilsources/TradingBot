// Package spark submits the notebook worker as a batch to spark-broker, the queue
// that owns the shared GPU machine (SPARK). TradingBot never starts anything on
// SPARK itself: the broker runs the command when its slot comes (mode "run").
package spark

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Project is the broker project name.
const Project = "tradingbot"

// Broker is a minimal spark-broker client.
type Broker struct {
	URL   string // e.g. http://spark-host:8100; empty = disabled
	Token string // optional bearer token
	HTTP  *http.Client
}

// Job is the subset of a broker job TradingBot reads.
type Job struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

type stage struct {
	Services    []string `json:"services"`
	Mode        string   `json:"mode"`
	Command     string   `json:"command"`
	EstimateMin int      `json:"estimate_min"`
}

type submitReq struct {
	Project  string  `json:"project"`
	Session  string  `json:"session"`
	Title    string  `json:"title"`
	Priority int     `json:"priority"`
	Resume   bool    `json:"resume"`
	Notify   bool    `json:"notify"`
	Stages   []stage `json:"stages"`
}

// Batch describes the worker batch.
type Batch struct {
	Dir         string // repo checkout on SPARK, e.g. ~/Code/TradingBot
	Service     string // broker service the batch rides along with (a profile slot)
	Priority    int
	EstimateMin int
	MaxMinutes  int // worker --max-minutes
}

// Command is the shell command the broker runs on SPARK (bash -lc). The env file
// lives in the checkout's gitignored run/ and holds TB_API_URL and WORKER_TOKEN.
func (b Batch) Command() string {
	return fmt.Sprintf("cd %s/py && set -a && . ../run/worker.env && set +a && "+
		"../run/uv/bin/uv run --frozen --extra worker python -m critic.worker --drain --max-minutes %d",
		b.Dir, b.MaxMinutes)
}

func (c *Broker) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.URL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("broker %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("broker %s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("broker %s %s: decode: %w", method, path, err)
		}
	}
	return nil
}

// Active lists the project's jobs that have not finished.
func (c *Broker) Active(ctx context.Context) ([]Job, error) {
	var js []Job
	if err := c.do(ctx, http.MethodGet, "/v1/jobs?project="+url.QueryEscape(Project), nil, &js); err != nil {
		return nil, err
	}
	out := js[:0]
	for _, j := range js {
		switch j.State {
		case "done", "failed", "cancelled", "orphaned":
		default:
			out = append(out, j)
		}
	}
	return out, nil
}

// Submit queues the worker batch and returns the broker job.
func (c *Broker) Submit(ctx context.Context, b Batch, title string) (Job, error) {
	var j Job
	err := c.do(ctx, http.MethodPost, "/v1/jobs", submitReq{
		Project: Project, Session: "orchestrator", Title: title, Priority: b.Priority,
		Resume: true,  // the worker checkpoints; SIGTERM + rerun is safe
		Notify: false, // hourly batches; the broker still reports failures
		Stages: []stage{{Services: []string{b.Service}, Mode: "run", Command: b.Command(), EstimateMin: b.EstimateMin}},
	}, &j)
	return j, err
}

// EnsureBatch submits a batch unless one is already queued or running.
// It returns the submitted job, or ok=false when one was already active.
func (c *Broker) EnsureBatch(ctx context.Context, b Batch, title string) (Job, bool, error) {
	act, err := c.Active(ctx)
	if err != nil {
		return Job{}, false, err
	}
	if len(act) > 0 {
		return act[0], false, nil
	}
	j, err := c.Submit(ctx, b, title)
	return j, err == nil, err
}

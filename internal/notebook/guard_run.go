package notebook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
)

// QueueCap bounds the on-disk queue of unsent heartbeats.
const QueueCap = 100

// Guard runs one tb-guard tick: observe, Decide, act, heartbeat.
type Guard struct {
	Env    Env
	Runner Runner
	Clock  clock.Clock
	HTTP   *http.Client
	Log    *slog.Logger
}

func (g *Guard) statePath() string { return filepath.Join(g.Env.VarDir, "guard.json") }
func (g *Guard) queuePath() string { return filepath.Join(g.Env.VarDir, "heartbeat-queue.json") }

// Tick performs one guard run. Errors of single probes or actions are logged
// and reported in the heartbeat; only state persistence errors are returned.
func (g *Guard) Tick(ctx context.Context) error {
	if g.Runner == nil {
		g.Runner = ExecRunner{}
	}
	if g.Log == nil {
		g.Log = slog.Default()
	}
	if g.HTTP == nil {
		g.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	var st GuardState
	if err := readJSON(g.statePath(), &st); err != nil {
		g.Log.Warn("guard state unreadable, starting fresh", "err", err)
	}
	obs, probe := g.observe(ctx)
	now := g.Clock.Now()
	acts, st := Decide(st, obs, now)

	var bootReport *BootReport
	var failures []string
	var reboot *Action
	for _, a := range acts {
		var err error
		switch a.Kind {
		case ActRestartNetwork:
			_, err = g.Runner.Run(ctx, time.Minute, "systemctl", "restart", "NetworkManager.service", "tailscaled.service")
		case ActRestartTailscale:
			_, err = g.Runner.Run(ctx, time.Minute, "systemctl", "restart", "tailscaled.service")
		case ActRestartWorker:
			_, err = g.Runner.Run(ctx, 2*time.Minute, "systemctl", "restart", "tb-critic.service")
		case ActWritePause:
			err = g.flag("pause", true)
		case ActClearPause:
			err = g.flag("pause", false)
		case ActWriteStop:
			err = g.flag("stop", true)
		case ActClearStop:
			err = g.flag("stop", false)
		case ActRunDoctor:
			rep, derr := Doctor(ctx, DoctorOptions{Runner: g.Runner, Env: &g.Env, HTTP: g.HTTP, Clock: g.Clock})
			err = derr
			sum := rep.Summary()
			st.LastDoctor = &sum
		case ActBootReport:
			br := g.bootReport(ctx)
			bootReport = &br
		case ActReboot:
			reboot = &a
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", a.Kind, err))
			g.Log.Error("guard action failed", "action", a.Kind, "err", err)
		} else if a.Kind != ActRunDoctor {
			g.Log.Info("guard action", "action", a.Kind, "reason", a.Reason)
		}
	}

	hb := Heartbeat{Host: g.Env.Host, Payload: g.payload(ctx, now, obs, probe, st, acts, failures), BootReport: bootReport}
	g.send(ctx, hb)

	if err := writeJSON(g.statePath(), st); err != nil {
		return fmt.Errorf("guard: save state: %w", err)
	}
	if reboot != nil {
		g.Log.Warn("guard reboot", "reason", reboot.Reason)
		if _, err := g.Runner.Run(ctx, time.Minute, "systemctl", "reboot"); err != nil {
			return fmt.Errorf("guard: reboot: %w", err)
		}
	}
	return nil
}

func (g *Guard) flag(name string, on bool) error {
	p := filepath.Join(g.Env.StateDir, name)
	if !on {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", p, err)
		}
		return nil
	}
	if err := os.MkdirAll(g.Env.StateDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", g.Env.StateDir, err)
	}
	if err := os.WriteFile(p, []byte("tb-guard\n"), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", p, err)
	}
	return nil
}

// probe holds the raw details of a tick that go into the heartbeat only.
type probe struct {
	GPU       *GPUInfo
	GPUErr    string
	Tailscale string
	TSOnline  bool
	Gateway   string
}

func (g *Guard) observe(ctx context.Context) (Observations, probe) {
	o := Observations{TempC: math.NaN(), BatteryPct: math.NaN()}
	var p probe
	if b, err := g.Runner.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		o.BootID = strings.TrimSpace(string(b))
	}

	p.Gateway = g.Env.Gateway
	if p.Gateway == "" {
		out, _ := g.Runner.Run(ctx, 0, "ip", "-4", "route", "show", "default")
		p.Gateway = ParseDefaultGateway(out)
	}
	if p.Gateway != "" {
		_, err := g.Runner.Run(ctx, 5*time.Second, "ping", "-c", "1", "-W", "2", p.Gateway)
		o.GatewayOK = err == nil
	}
	o.APIOK = g.Env.APIURL != "" && apiHealthz(ctx, g.HTTP, g.Env.APIURL) == nil

	if out, _ := g.Runner.Run(ctx, 0, "systemctl", "is-active", "tailscaled.service"); strings.TrimSpace(out) == "active" {
		ts, _ := g.Runner.Run(ctx, 0, "tailscale", "status", "--json")
		if st, err := ParseTailscaleStatus(ts); err == nil {
			p.Tailscale = st.BackendState
			p.TSOnline = st.Self != nil && st.Self.Online
			o.TailscaleOK = st.BackendState == "Running"
		}
	} else {
		p.Tailscale = "tailscaled " + strings.TrimSpace(out)
	}

	// lspci -d 10de: lists NVIDIA devices. A missing lspci must not look like
	// a lost GPU, so its failure counts as "on bus".
	pci, err := g.Runner.Run(ctx, 0, "lspci", "-d", "10de:")
	o.GPUOnBus = err != nil || strings.TrimSpace(pci) != ""
	if gi, err := queryGPU(ctx, g.Runner); err == nil {
		o.SMIOK, o.TempC, p.GPU = true, gi.TempC, &gi
	} else {
		p.GPUErr = err.Error()
	}
	if klog, _ := g.Runner.Run(ctx, 0, "journalctl", "-k", "--since=-2min", "--no-pager", "-q", "-o", "cat"); strings.Contains(klog, "NVRM: Xid") {
		o.Xid = true
	}

	o.OnBattery, o.BatteryPct = g.power()
	return o, p
}

// ParseDefaultGateway reads the gateway from `ip -4 route show default`.
func ParseDefaultGateway(out string) string {
	f := strings.Fields(out)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "via" {
			return f[i+1]
		}
	}
	return ""
}

// power reads /sys/class/power_supply: on battery when no mains supply is
// online and a battery is discharging.
func (g *Guard) power() (onBattery bool, pct float64) {
	pct = math.NaN()
	supplies, _ := g.Runner.Glob("/sys/class/power_supply/*")
	read := func(dir, f string) string {
		b, _ := g.Runner.ReadFile(filepath.Join(dir, f))
		return strings.TrimSpace(string(b))
	}
	mains, mainsOnline, discharging := false, false, false
	for _, d := range supplies {
		switch read(d, "type") {
		case "Mains":
			mains = true
			mainsOnline = mainsOnline || read(d, "online") == "1"
		case "Battery":
			if v, err := strconv.ParseFloat(read(d, "capacity"), 64); err == nil {
				pct = v
			}
			discharging = discharging || read(d, "status") == "Discharging"
		}
	}
	return (mains && !mainsOnline) || (!mains && discharging), pct
}

// Heartbeat is the body of POST /v1/heartbeat.
type Heartbeat struct {
	Host       string         `json:"host"`
	Payload    map[string]any `json:"payload"`
	BootReport *BootReport    `json:"boot_report,omitempty"`
}

func (g *Guard) payload(ctx context.Context, now time.Time, o Observations, p probe, st GuardState,
	acts []Action, failures []string) map[string]any {
	m := map[string]any{
		"ts":          now,
		"boot_id":     o.BootID,
		"net":         map[string]any{"gateway": p.Gateway, "gateway_ok": o.GatewayOK, "api_ok": o.APIOK, "down_since": nilIfZero(st.NetDownSince)},
		"tailscale":   map[string]any{"backend_state": p.Tailscale, "online": p.TSOnline},
		"gpu":         map[string]any{"on_bus": o.GPUOnBus, "smi_ok": o.SMIOK, "xid": o.Xid, "info": p.GPU, "error": p.GPUErr},
		"power":       map[string]any{"on_battery": o.OnBattery, "battery_pct": nanToNil(o.BatteryPct)},
		"reboots_24h": len(st.Reboots),
		"paused":      st.Paused,
		"stopped":     st.Stopped,
		"actions":     acts,
		"failures":    failures,
		"doctor":      st.LastDoctor,
	}
	var alerts []string
	for _, a := range acts {
		if a.Kind == ActAlert {
			alerts = append(alerts, a.Reason)
		}
	}
	m["alerts"] = alerts
	if b, err := g.Runner.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			up, _ := strconv.ParseFloat(f[0], 64)
			m["uptime_s"] = int64(up)
		}
	}
	if b, err := g.Runner.ReadFile("/proc/meminfo"); err == nil {
		mi := ParseMeminfo(string(b))
		m["ram"] = map[string]any{"total_kb": mi["MemTotal"], "available_kb": mi["MemAvailable"],
			"swap_total_kb": mi["SwapTotal"], "swap_free_kb": mi["SwapFree"]}
	}
	if out, err := g.Runner.Run(ctx, 0, "df", "-P", "/", g.Env.VarDir); err == nil || out != "" {
		m["disk"] = ParseDF(out)
	}
	sh, _ := g.Runner.Run(ctx, 0, "systemctl", "show", "tb-critic.service", "-p", "ActiveState", "-p", "SubState", "-p", "NRestarts")
	w := kv(sh)
	m["worker"] = map[string]any{"active_state": w["ActiveState"], "sub_state": w["SubState"], "n_restarts": w["NRestarts"]}
	if b, err := os.ReadFile(filepath.Join(g.Env.StateDir, "status.json")); err == nil && json.Valid(b) {
		m["last_job"] = json.RawMessage(b)
	}
	return m
}

// ParseMeminfo parses /proc/meminfo into kB values.
func ParseMeminfo(s string) map[string]int64 {
	m := map[string]int64{}
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		if f := strings.Fields(v); len(f) > 0 {
			n, _ := strconv.ParseInt(f[0], 10, 64)
			m[k] = n
		}
	}
	return m
}

func nilIfZero(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func nanToNil(f float64) any {
	if math.IsNaN(f) {
		return nil
	}
	return f
}

// BootReport describes how the previous boot ended (plan ch. 18).
type BootReport struct {
	CleanShutdown *bool             `json:"clean_shutdown"` // nil when unknown (no previous boot in journal)
	LastLines     []string          `json:"last_lines,omitempty"`
	Errors        []string          `json:"errors"`
	Pstore        map[string]string `json:"pstore,omitempty"`
}

func (g *Guard) bootReport(ctx context.Context) BootReport {
	var br BootReport
	if tail, err := g.Runner.Run(ctx, 0, "journalctl", "-b", "-1", "-n", "30", "--no-pager", "-q", "-o", "cat"); err == nil && strings.TrimSpace(tail) != "" {
		clean := CleanShutdown(tail)
		br.CleanShutdown = &clean
		br.LastLines = lines(tail, 10)
	}
	errs, _ := g.Runner.Run(ctx, 0, "journalctl", "-b", "-1", "-p", "err", "-n", "50", "--no-pager", "-q")
	br.Errors = lines(errs, 50)
	files, _ := g.Runner.Glob("/sys/fs/pstore/*")
	for _, f := range files {
		b, err := g.Runner.ReadFile(f)
		if err != nil {
			continue
		}
		if len(b) > 64<<10 {
			b = b[len(b)-64<<10:]
		}
		if br.Pstore == nil {
			br.Pstore = map[string]string{}
		}
		br.Pstore[filepath.Base(f)] = string(b)
	}
	return br
}

// CleanShutdown reports whether the last journal lines of a boot show an
// orderly shutdown or reboot.
func CleanShutdown(tail string) bool {
	for _, marker := range []string{
		"Reached target shutdown.target", "Reached target Shutdown", "Reached target System Shutdown",
		"Reached target System Power Off", "Reached target System Reboot", "Reached target final.target",
		"Journal stopped",
	} {
		if strings.Contains(tail, marker) {
			return true
		}
	}
	return false
}

func lines(s string, n int) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// send posts the heartbeat, then flushes queued ones; on failure the current
// heartbeat is queued (oldest dropped beyond QueueCap).
func (g *Guard) send(ctx context.Context, hb Heartbeat) {
	body, err := json.Marshal(hb)
	if err != nil {
		g.Log.Error("heartbeat marshal", "err", err)
		return
	}
	var queue []json.RawMessage
	_ = readJSON(g.queuePath(), &queue)
	if err := g.post(ctx, body); err != nil {
		g.Log.Warn("heartbeat not sent, queued", "err", err, "queued", len(queue)+1)
		queue = append(queue, body)
		if len(queue) > QueueCap {
			queue = queue[len(queue)-QueueCap:]
		}
	} else {
		sent := 0
		for _, q := range queue {
			if g.post(ctx, q) != nil {
				break
			}
			sent++
		}
		queue = queue[sent:]
		if sent > 0 {
			g.Log.Info("queued heartbeats flushed", "sent", sent, "left", len(queue))
		}
	}
	if err := writeJSON(g.queuePath(), queue); err != nil {
		g.Log.Error("heartbeat queue save", "err", err)
	}
}

func (g *Guard) post(ctx context.Context, body []byte) error {
	if g.Env.APIURL == "" {
		return errors.New("TB_API_URL not set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.Env.APIURL+"/v1/heartbeat", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("heartbeat: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.Env.Token)
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("heartbeat: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("heartbeat: status %d", resp.StatusCode)
	}
	return nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s: %w", path, err)
	}
	return nil
}

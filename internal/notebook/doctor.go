package notebook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lioilsources/TradingBot/internal/clock"
)

// Status of one doctor check.
type Status string

const (
	Pass Status = "PASS"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

// Check is one line of the doctor report.
type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Reason string `json:"reason"`
}

// Report is the result of `tb doctor notebook`.
type Report struct {
	At     time.Time `json:"at"`
	Checks []Check   `json:"checks"`
}

// Count returns the number of checks with status s.
func (r Report) Count(s Status) int {
	n := 0
	for _, c := range r.Checks {
		if c.Status == s {
			n++
		}
	}
	return n
}

// OK is true when no check failed (warnings are allowed).
func (r Report) OK() bool { return r.Count(Fail) == 0 }

// Print writes one line per check and a summary.
func (r Report) Print(w io.Writer) {
	width := 0
	for _, c := range r.Checks {
		width = max(width, len(c.Name))
	}
	for _, c := range r.Checks {
		fmt.Fprintf(w, "%-4s  %-*s  %s\n", c.Status, width, c.Name, c.Reason)
	}
	fmt.Fprintf(w, "\n%d pass, %d warn, %d fail\n", r.Count(Pass), r.Count(Warn), r.Count(Fail))
}

// Summary is the compact form cached by tb-guard and sent in heartbeats.
type Summary struct {
	At     time.Time `json:"at"`
	Pass   int       `json:"pass"`
	Warn   int       `json:"warn"`
	Fail   int       `json:"fail"`
	Issues []Check   `json:"issues,omitempty"` // non-PASS checks
}

func (r Report) Summary() Summary {
	s := Summary{At: r.At, Pass: r.Count(Pass), Warn: r.Count(Warn), Fail: r.Count(Fail)}
	for _, c := range r.Checks {
		if c.Status != Pass {
			s.Issues = append(s.Issues, c)
		}
	}
	return s
}

// DoctorOptions configures Doctor; zero values come from LoadEnv, ExecRunner,
// clock.System and a 10 s HTTP client.
type DoctorOptions struct {
	Runner Runner
	Env    *Env
	HTTP   *http.Client
	Clock  clock.Clock
}

type doctor struct {
	r   Runner
	env Env
	hc  *http.Client
	clk clock.Clock
}

// Doctor checks every row of the plan ch. 18 table on this machine.
// The error is non-nil only if the report could not be produced at all.
func Doctor(ctx context.Context, o DoctorOptions) (Report, error) {
	d := doctor{r: o.Runner, hc: o.HTTP, clk: o.Clock}
	if d.r == nil {
		d.r = ExecRunner{}
	}
	if o.Env != nil {
		d.env = *o.Env
	} else {
		d.env = LoadEnv()
	}
	if d.hc == nil {
		d.hc = &http.Client{Timeout: 10 * time.Second}
	}
	if d.clk == nil {
		d.clk = clock.System{}
	}
	checks := []func(context.Context) []Check{
		d.tailscale, d.ssh, d.logind, d.sleepMasked, d.wifi, d.earlyoom,
		d.memoryMax, d.oomAdjust, d.watchdog, d.kernelPanic, d.journald,
		d.timeSync, d.aptHolds, d.unattended, d.units, d.gpu, d.disk,
		d.luks, d.battery, d.wakeOnLAN, d.api,
	}
	rep := Report{At: d.clk.Now()}
	for _, c := range checks {
		if err := ctx.Err(); err != nil {
			return rep, fmt.Errorf("doctor: %w", err)
		}
		rep.Checks = append(rep.Checks, c(ctx)...)
	}
	return rep, nil
}

func pass(name, f string, a ...any) Check { return Check{name, Pass, fmt.Sprintf(f, a...)} }
func warn(name, f string, a ...any) Check { return Check{name, Warn, fmt.Sprintf(f, a...)} }
func fail(name, f string, a ...any) Check { return Check{name, Fail, fmt.Sprintf(f, a...)} }

func (d doctor) run(ctx context.Context, name string, args ...string) (string, error) {
	return d.r.Run(ctx, 0, name, args...)
}

// isActive reports `systemctl is-active` for one unit.
func (d doctor) isActive(ctx context.Context, unit string) string {
	out, _ := d.run(ctx, "systemctl", "is-active", unit)
	if s := strings.TrimSpace(out); s != "" {
		return s
	}
	return "unknown"
}

func (d doctor) unitActive(ctx context.Context, name, unit string) Check {
	if s := d.isActive(ctx, unit); s != "active" {
		return fail(name, "%s is %s", unit, s)
	}
	return pass(name, "%s active", unit)
}

func (d doctor) show(ctx context.Context, unit string, props ...string) map[string]string {
	args := []string{"show"}
	if unit != "" {
		args = append(args, unit)
	}
	for _, p := range props {
		args = append(args, "-p", p)
	}
	out, _ := d.run(ctx, "systemctl", args...)
	return kv(out)
}

// --- Access 1: Tailscale ---

// TailscaleStatus is the subset of `tailscale status --json` we read
// (ipnstate.Status / ipnstate.PeerStatus in tailscale.com).
type TailscaleStatus struct {
	BackendState string `json:"BackendState"`
	Self         *struct {
		HostName  string     `json:"HostName"`
		DNSName   string     `json:"DNSName"`
		Online    bool       `json:"Online"`
		Expired   bool       `json:"Expired"`
		KeyExpiry *time.Time `json:"KeyExpiry"` // absent when key expiry is disabled
	} `json:"Self"`
}

// ParseTailscaleStatus decodes `tailscale status --json`.
func ParseTailscaleStatus(out string) (TailscaleStatus, error) {
	var s TailscaleStatus
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		return s, fmt.Errorf("tailscale status: %w", err)
	}
	return s, nil
}

func (d doctor) tailscale(ctx context.Context) []Check {
	checks := []Check{d.unitActive(ctx, "tailscaled", "tailscaled.service")}
	out, err := d.run(ctx, "tailscale", "status", "--json")
	st, perr := ParseTailscaleStatus(out)
	if err != nil && out == "" || perr != nil {
		return append(checks, fail("tailscale backend", "tailscale status --json: %v", errors.Join(err, perr)))
	}
	checks = append(checks, tailscaleChecks(st, d.clk.Now())...)
	prefs, _ := d.run(ctx, "tailscale", "debug", "prefs")
	var p struct{ RunSSH bool }
	switch {
	case json.Unmarshal([]byte(prefs), &p) != nil:
		checks = append(checks, warn("tailscale ssh", "cannot read `tailscale debug prefs` (run as root?)"))
	case p.RunSSH:
		checks = append(checks, pass("tailscale ssh", "RunSSH on"))
	default:
		checks = append(checks, fail("tailscale ssh", "Tailscale SSH off: run `tailscale set --ssh`"))
	}
	return checks
}

func tailscaleChecks(st TailscaleStatus, now time.Time) []Check {
	var cs []Check
	if st.BackendState == "Running" && st.Self != nil && st.Self.Online {
		cs = append(cs, pass("tailscale backend", "Running as %s", strings.TrimSuffix(st.Self.DNSName, ".")))
	} else {
		cs = append(cs, fail("tailscale backend", "BackendState=%s online=%v", st.BackendState, st.Self != nil && st.Self.Online))
	}
	switch {
	case st.Self == nil:
		cs = append(cs, fail("tailscale key expiry", "no Self in status"))
	case st.Self.Expired:
		cs = append(cs, fail("tailscale key expiry", "node key EXPIRED: re-login and disable key expiry in the admin console"))
	case st.Self.KeyExpiry == nil:
		cs = append(cs, pass("tailscale key expiry", "disabled"))
	default:
		days := st.Self.KeyExpiry.Sub(now).Hours() / 24
		cs = append(cs, fail("tailscale key expiry", "key expires %s (in %.0f days): disable key expiry for this machine in the admin console",
			st.Self.KeyExpiry.UTC().Format(time.DateOnly), days))
	}
	return cs
}

// --- Access 2: OpenSSH ---

func (d doctor) ssh(ctx context.Context) []Check {
	var cs []Check
	svc, sock := d.isActive(ctx, "ssh.service"), d.isActive(ctx, "ssh.socket")
	if svc == "active" || sock == "active" {
		cs = append(cs, pass("sshd", "ssh.service %s, ssh.socket %s", svc, sock))
	} else {
		cs = append(cs, fail("sshd", "neither ssh.service nor ssh.socket is active (apt install openssh-server)"))
	}
	out, err := d.run(ctx, "sshd", "-T")
	if err != nil && out == "" {
		return append(cs, warn("sshd keys only", "sshd -T failed (run as root): %v", err))
	}
	return append(cs, sshdChecks(out))
}

func sshdChecks(sshdT string) Check {
	conf := map[string]string{}
	for _, l := range strings.Split(sshdT, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			conf[strings.ToLower(k)] = strings.TrimSpace(v)
		}
	}
	var bad []string
	for k, want := range map[string]string{
		"passwordauthentication":       "no",
		"kbdinteractiveauthentication": "no",
		"pubkeyauthentication":         "yes",
	} {
		if v, ok := conf[k]; ok && v != want {
			bad = append(bad, k+" "+v)
		}
	}
	if _, ok := conf["passwordauthentication"]; !ok {
		return warn("sshd keys only", "PasswordAuthentication not in sshd -T output")
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fail("sshd keys only", "set in sshd_config.d: %s", strings.Join(bad, ", "))
	}
	return pass("sshd keys only", "PasswordAuthentication no")
}

// --- Sleep ---

func (d doctor) logind(ctx context.Context) []Check {
	vals := map[string]string{}
	for _, p := range []string{"HandleLidSwitch", "HandleLidSwitchExternalPower", "HandleLidSwitchDocked", "IdleAction"} {
		out, _ := d.run(ctx, "busctl", "get-property", "org.freedesktop.login1", "/org/freedesktop/login1",
			"org.freedesktop.login1.Manager", p)
		vals[p] = ParseBusctlString(out)
	}
	return []Check{logindCheck(vals)}
}

// ParseBusctlString turns `s "ignore"` into ignore.
func ParseBusctlString(out string) string {
	out = strings.TrimSpace(out)
	if v, ok := strings.CutPrefix(out, "s "); ok {
		return strings.Trim(v, `"`)
	}
	return out
}

func logindCheck(vals map[string]string) Check {
	var bad []string
	for k, v := range vals {
		if v != "ignore" {
			bad = append(bad, fmt.Sprintf("%s=%q", k, v))
		}
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fail("logind lid/idle", "not effective: %s (drop-in installed? reboot to apply)", strings.Join(bad, " "))
	}
	return pass("logind lid/idle", "lid and idle ignored")
}

func (d doctor) sleepMasked(ctx context.Context) []Check {
	units := MaskedUnits()
	out, _ := d.run(ctx, "systemctl", append([]string{"is-enabled"}, units...)...)
	return []Check{maskedCheck(units, out)}
}

func maskedCheck(units []string, isEnabled string) Check {
	lines := strings.Fields(isEnabled)
	var bad []string
	for i, u := range units {
		if i >= len(lines) || lines[i] != "masked" {
			bad = append(bad, u)
		}
	}
	if len(bad) > 0 {
		return fail("sleep targets masked", "not masked: %s", strings.Join(bad, " "))
	}
	return pass("sleep targets masked", "%d targets masked", len(units))
}

// --- Network ---

func (d doctor) wifi(ctx context.Context) []Check {
	out, err := d.run(ctx, "nmcli", "-t", "-f", "DEVICE,TYPE,STATE", "device")
	if err != nil && out == "" {
		return []Check{warn("wifi powersave", "nmcli failed: %v", err)}
	}
	devs := nmDevices(out, "wifi")
	if len(devs) == 0 {
		return []Check{pass("wifi powersave", "no connected Wi-Fi (ethernet)")}
	}
	var bad []string
	for _, dev := range devs {
		ps, _ := d.run(ctx, "iw", "dev", dev, "get", "power_save")
		if !strings.Contains(strings.ToLower(ps), "power save: off") {
			bad = append(bad, fmt.Sprintf("%s: %q", dev, strings.TrimSpace(ps)))
		}
	}
	if len(bad) > 0 {
		return []Check{fail("wifi powersave", "power save not off on %s (wifi.powersave = 2, reconnect)", strings.Join(bad, ", "))}
	}
	return []Check{pass("wifi powersave", "off on %s", strings.Join(devs, " "))}
}

// nmDevices lists connected devices of type typ from `nmcli -t -f DEVICE,TYPE,STATE device`.
func nmDevices(out, typ string) []string {
	var devs []string
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) >= 3 && f[1] == typ && strings.HasPrefix(f[2], "connected") {
			devs = append(devs, f[0])
		}
	}
	return devs
}

// --- Memory ---

func (d doctor) earlyoom(ctx context.Context) []Check {
	return []Check{d.unitActive(ctx, "earlyoom", "earlyoom.service")}
}

func (d doctor) memoryMax(ctx context.Context) []Check {
	m := d.show(ctx, "tb-critic.service", "MemoryMax")
	v := m["MemoryMax"]
	if v == "" || v == "infinity" {
		return []Check{fail("tb-critic MemoryMax", "MemoryMax=%q, want 75%%", v)}
	}
	if b, err := strconv.ParseUint(v, 10, 64); err == nil {
		return []Check{pass("tb-critic MemoryMax", "%.1f GiB", float64(b)/(1<<30))}
	}
	return []Check{pass("tb-critic MemoryMax", "%s", v)}
}

func (d doctor) oomAdjust(ctx context.Context) []Check {
	var cs []Check
	for _, u := range []string{"ssh.service", "tailscaled.service"} {
		m := d.show(ctx, u, "OOMScoreAdjust", "MainPID")
		cs = append(cs, d.oomCheck(u, m))
	}
	return cs
}

func (d doctor) oomCheck(unit string, m map[string]string) Check {
	name := "OOMScoreAdjust " + strings.TrimSuffix(unit, ".service")
	if m["OOMScoreAdjust"] != "-900" {
		return fail(name, "configured %q, want -900", m["OOMScoreAdjust"])
	}
	if pid := m["MainPID"]; pid != "" && pid != "0" {
		live, err := d.r.ReadFile("/proc/" + pid + "/oom_score_adj")
		if err == nil && strings.TrimSpace(string(live)) != "-900" {
			return warn(name, "configured -900, running process has %s: restart the unit or reboot", strings.TrimSpace(string(live)))
		}
	}
	return pass(name, "-900")
}

// --- Hangs ---

func (d doctor) watchdog(ctx context.Context) []Check {
	m := d.show(ctx, "", "RuntimeWatchdogUSec", "RebootWatchdogUSec")
	devs, _ := d.r.Glob("/dev/watchdog*")
	wd, _ := d.run(ctx, "wdctl")
	return watchdogChecks(m, devs, wd)
}

func watchdogChecks(m map[string]string, devs []string, wdctl string) []Check {
	var cs []Check
	rt := m["RuntimeWatchdogUSec"]
	if rt == "" || rt == "0" || rt == "infinity" {
		cs = append(cs, fail("systemd watchdog", "RuntimeWatchdogUSec=%q (system.conf.d drop-in + daemon-reexec)", rt))
	} else {
		cs = append(cs, pass("systemd watchdog", "runtime %s, reboot %s", rt, m["RebootWatchdogUSec"]))
	}
	identity := ""
	for _, l := range strings.Split(wdctl, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Identity:"); ok {
			identity = strings.TrimSpace(v)
		}
	}
	switch {
	case len(devs) == 0:
		cs = append(cs, fail("watchdog device", "no /dev/watchdog*: modprobe softdog (install does it)"))
	case strings.Contains(strings.ToLower(identity), "softdog"):
		cs = append(cs, warn("watchdog device", "softdog only: catches hung userspace, not a hard-frozen kernel"))
	case identity == "":
		cs = append(cs, warn("watchdog device", "%s present, wdctl gave no identity (run as root)", devs[0]))
	default:
		cs = append(cs, pass("watchdog device", "%s", identity))
	}
	return cs
}

func (d doctor) kernelPanic(ctx context.Context) []Check {
	read := func(p string) string {
		b, _ := d.r.ReadFile(p)
		return strings.TrimSpace(string(b))
	}
	panicS, oops := read("/proc/sys/kernel/panic"), read("/proc/sys/kernel/panic_on_oops")
	var cs []Check
	if n, err := strconv.Atoi(panicS); err != nil || n <= 0 {
		cs = append(cs, fail("kernel.panic", "kernel.panic=%q: a panic hangs forever", panicS))
	} else {
		cs = append(cs, pass("kernel.panic", "reboot %d s after panic", n))
	}
	if oops != "1" {
		cs = append(cs, warn("kernel.panic_on_oops", "panic_on_oops=%q", oops))
	} else {
		cs = append(cs, pass("kernel.panic_on_oops", "1"))
	}
	return cs
}

// --- Disk ---

// EffectiveConf returns the last value of key in `systemd-analyze cat-config`
// output (later files override earlier ones).
func EffectiveConf(catConfig, key string) string {
	v := ""
	for _, l := range strings.Split(catConfig, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";") {
			continue
		}
		if k, val, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == key {
			v = strings.TrimSpace(val)
		}
	}
	return v
}

func (d doctor) journald(ctx context.Context) []Check {
	cfg, _ := d.run(ctx, "systemd-analyze", "cat-config", "systemd/journald.conf")
	storage, maxUse := EffectiveConf(cfg, "Storage"), EffectiveConf(cfg, "SystemMaxUse")
	dirs, _ := d.r.Glob("/var/log/journal/*")
	switch {
	case storage != "persistent" && !(storage == "" || storage == "auto"):
		return []Check{fail("journald persistent", "Storage=%s", storage)}
	case len(dirs) == 0:
		return []Check{fail("journald persistent", "/var/log/journal is empty: journal is volatile, boot_report cannot see the last boot")}
	case maxUse == "":
		return []Check{warn("journald persistent", "persistent, SystemMaxUse not capped")}
	}
	return []Check{pass("journald persistent", "Storage=%s SystemMaxUse=%s", storage, maxUse)}
}

func (d doctor) disk(ctx context.Context) []Check {
	out, err := d.run(ctx, "df", "-P", "/", varDir)
	if err != nil && out == "" {
		return []Check{fail("disk free", "df: %v", err)}
	}
	var cs []Check
	seen := map[string]bool{}
	for _, u := range ParseDF(out) {
		if seen[u.Mount] {
			continue
		}
		seen[u.Mount] = true
		name := "disk free " + u.Mount
		if u.FreePct < 10 {
			cs = append(cs, fail(name, "%.0f %% free", u.FreePct))
		} else {
			cs = append(cs, pass(name, "%.0f %% free", u.FreePct))
		}
	}
	if len(cs) == 0 {
		cs = append(cs, fail("disk free", "cannot parse df output"))
	}
	return cs
}

// DiskUsage is one row of `df -P`.
type DiskUsage struct {
	Mount   string  `json:"mount"`
	SizeKB  uint64  `json:"size_kb"`
	AvailKB uint64  `json:"avail_kb"`
	FreePct float64 `json:"free_pct"`
}

// ParseDF parses POSIX `df -P` output.
func ParseDF(out string) []DiskUsage {
	var rows []DiskUsage
	for i, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(l)
		if i == 0 || len(f) < 6 {
			continue
		}
		size, err1 := strconv.ParseUint(f[1], 10, 64)
		avail, err2 := strconv.ParseUint(f[3], 10, 64)
		if err1 != nil || err2 != nil || size == 0 {
			continue
		}
		rows = append(rows, DiskUsage{Mount: f[5], SizeKB: size, AvailKB: avail, FreePct: 100 * float64(avail) / float64(size)})
	}
	return rows
}

// --- Time ---

func (d doctor) timeSync(ctx context.Context) []Check {
	out, _ := d.run(ctx, "timedatectl", "show", "-p", "NTPSynchronized", "-p", "NTP")
	m := kv(out)
	switch {
	case m["NTP"] != "yes":
		return []Check{fail("time sync", "NTP=%q: enable systemd-timesyncd or chrony", m["NTP"])}
	case m["NTPSynchronized"] != "yes":
		return []Check{fail("time sync", "NTPSynchronized=%q", m["NTPSynchronized"])}
	}
	return []Check{pass("time sync", "NTP synchronized")}
}

// --- Updates ---

func (d doctor) aptHolds(ctx context.Context) []Check {
	list, err := d.run(ctx, "dpkg-query", "-W", "-f=${Package}\t${db:Status-Abbrev}\n")
	if err != nil && list == "" {
		return []Check{warn("apt holds", "dpkg-query failed: %v", err)}
	}
	want := HoldCandidates(list)
	held, _ := d.run(ctx, "apt-mark", "showhold")
	return []Check{holdsCheck(want, held)}
}

func holdsCheck(want []string, showhold string) Check {
	if len(want) == 0 {
		return warn("apt holds", "no kernel/NVIDIA meta packages found to hold")
	}
	if miss := missingHolds(want, showhold); len(miss) > 0 {
		return fail("apt holds", "not held: %s", strings.Join(miss, " "))
	}
	return pass("apt holds", "%d kernel/NVIDIA packages held", len(want))
}

func (d doctor) unattended(ctx context.Context) []Check {
	if st, _ := d.run(ctx, "dpkg-query", "-W", "-f=${db:Status-Abbrev}", "unattended-upgrades"); !strings.HasPrefix(st, "ii") {
		return []Check{pass("unattended reboot off", "unattended-upgrades not installed")}
	}
	out, _ := d.run(ctx, "apt-config", "dump", "Unattended-Upgrade")
	return []Check{unattendedCheck(out)}
}

func unattendedCheck(dump string) Check {
	reboot, blNvidia, blKernel := "", false, false
	for _, l := range strings.Split(dump, "\n") {
		l = strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "Unattended-Upgrade::Automatic-Reboot "); ok {
			reboot = strings.Trim(v, `";`)
		}
		if strings.HasPrefix(l, "Unattended-Upgrade::Package-Blacklist:: ") {
			blNvidia = blNvidia || strings.Contains(l, `"nvidia-`)
			blKernel = blKernel || strings.Contains(l, `"linux-image-`)
		}
	}
	switch {
	case reboot == "true":
		return fail("unattended reboot off", "Automatic-Reboot true")
	case !blNvidia || !blKernel:
		return warn("unattended reboot off", "reboot %q, but kernel/nvidia not blacklisted (holds still protect)", reboot)
	}
	return pass("unattended reboot off", "no auto reboot; kernel and nvidia blacklisted")
}

// --- Service ---

func (d doctor) units(ctx context.Context) []Check {
	return []Check{
		d.unitActive(ctx, "tb-critic", "tb-critic.service"),
		d.unitActive(ctx, "tb-guard.timer", "tb-guard.timer"),
	}
}

// GPUInfo is one line of the nvidia-smi query.
type GPUInfo struct {
	Name       string  `json:"name"`
	Driver     string  `json:"driver"`
	TempC      float64 `json:"temp_c"`
	MemUsedMB  float64 `json:"mem_used_mb"`
	MemTotalMB float64 `json:"mem_total_mb"`
	UtilPct    float64 `json:"util_pct"`
}

var gpuQueryArgs = []string{"--query-gpu=name,driver_version,temperature.gpu,memory.used,memory.total,utilization.gpu", "--format=csv,noheader,nounits"}

// ParseGPU parses the first GPU of the nvidia-smi CSV query.
func ParseGPU(out string) (GPUInfo, error) {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	f := strings.Split(line, ",")
	if len(f) != 6 {
		return GPUInfo{}, fmt.Errorf("nvidia-smi: unexpected output %q", line)
	}
	num := func(s string) float64 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return math.NaN() // "[N/A]" on some laptop GPUs
		}
		return v
	}
	return GPUInfo{strings.TrimSpace(f[0]), strings.TrimSpace(f[1]), num(f[2]), num(f[3]), num(f[4]), num(f[5])}, nil
}

// GPUTimeout is how long nvidia-smi may take before the GPU counts as hung.
const GPUTimeout = 10 * time.Second

func queryGPU(ctx context.Context, r Runner) (GPUInfo, error) {
	out, err := r.Run(ctx, GPUTimeout, "nvidia-smi", gpuQueryArgs...)
	if err != nil {
		return GPUInfo{}, err
	}
	return ParseGPU(out)
}

func (d doctor) gpu(ctx context.Context) []Check {
	g, err := queryGPU(ctx, d.r)
	if err != nil {
		return []Check{fail("gpu", "%v", err)}
	}
	return []Check{pass("gpu", "%s, driver %s, %.0f °C", g.Name, g.Driver, g.TempC)}
}

// DoctorGPU is `tb doctor gpu` (ExecStartPre of tb-critic): nil when
// nvidia-smi answers within 10 s with at least one GPU.
func DoctorGPU(ctx context.Context) error {
	g, err := queryGPU(ctx, ExecRunner{})
	if err != nil {
		return fmt.Errorf("doctor gpu: %w", err)
	}
	if g.Name == "" {
		return errors.New("doctor gpu: no GPU reported")
	}
	return nil
}

// --- Owner tasks (WARN only) ---

func (d doctor) luks(ctx context.Context) []Check {
	src, _ := d.run(ctx, "findmnt", "-no", "SOURCE", "/")
	types := ""
	if s := strings.TrimSpace(src); s != "" {
		types, _ = d.run(ctx, "lsblk", "-s", "-no", "TYPE", s)
	}
	crypttab, _ := d.r.ReadFile("/etc/crypttab")
	return []Check{luksCheck(types, string(crypttab))}
}

func luksCheck(lsblkTypes, crypttab string) Check {
	for _, t := range strings.Fields(lsblkTypes) {
		if t == "crypt" {
			return warn("disk encryption", "root is on LUKS: unattended reboot stops at the passphrase (TPM unlock or no encryption)")
		}
	}
	for _, l := range strings.Split(crypttab, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			return warn("disk encryption", "/etc/crypttab has entries: check they do not prompt at boot")
		}
	}
	return pass("disk encryption", "root not encrypted")
}

func (d doctor) battery(ctx context.Context) []Check {
	bats, _ := d.r.Glob("/sys/class/power_supply/BAT*")
	if len(bats) == 0 {
		return []Check{pass("battery charge limit", "no battery")}
	}
	b, err := d.r.ReadFile(filepath.Join(bats[0], "charge_control_end_threshold"))
	if err != nil {
		return []Check{warn("battery charge limit", "%s has no charge_control_end_threshold: set a 60–80 %% limit in BIOS/TLP if possible", filepath.Base(bats[0]))}
	}
	v, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if v > 80 {
		return []Check{warn("battery charge limit", "end threshold %d %%, want 60–80 %%", v)}
	}
	return []Check{pass("battery charge limit", "end threshold %d %%", v)}
}

func (d doctor) wakeOnLAN(ctx context.Context) []Check {
	out, _ := d.run(ctx, "nmcli", "-t", "-f", "DEVICE,TYPE,STATE", "device")
	eths := nmDevices(out, "ethernet")
	if len(eths) == 0 {
		return []Check{warn("wake-on-lan", "no connected ethernet: `tb notebook wake` cannot reach this machine")}
	}
	et, _ := d.run(ctx, "ethtool", eths[0])
	for _, l := range strings.Split(et, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Wake-on:"); ok {
			if strings.Contains(v, "g") {
				return []Check{pass("wake-on-lan", "%s Wake-on: %s", eths[0], strings.TrimSpace(v))}
			}
			return []Check{warn("wake-on-lan", "%s Wake-on: %s (nmcli c modify <conn> 802-3-ethernet.wake-on-lan magic)", eths[0], strings.TrimSpace(v))}
		}
	}
	return []Check{warn("wake-on-lan", "cannot read Wake-on for %s (run as root)", eths[0])}
}

// --- API ---

func (d doctor) api(ctx context.Context) []Check {
	if d.env.APIURL == "" {
		return []Check{fail("api reachable", "TB_API_URL not set (%s)", WorkerEnvPath)}
	}
	if err := apiHealthz(ctx, d.hc, d.env.APIURL); err != nil {
		return []Check{fail("api reachable", "%v", err)}
	}
	drift, err := ClockDrift(ctx, d.hc, d.clk, d.env.APIURL, d.env.Token)
	if err != nil {
		return []Check{pass("api reachable", "%s/healthz ok", d.env.APIURL), fail("clock drift", "%v", err)}
	}
	cs := []Check{pass("api reachable", "%s/healthz ok", d.env.APIURL)}
	if drift.Abs() >= time.Second {
		return append(cs, fail("clock drift", "%s vs api", drift.Round(time.Millisecond)))
	}
	return append(cs, pass("clock drift", "%s vs api", drift.Round(time.Millisecond)))
}

func apiHealthz(ctx context.Context, hc *http.Client, base string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return fmt.Errorf("healthz: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("healthz: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: status %d", resp.StatusCode)
	}
	return nil
}

// ClockDrift returns local minus server time from GET /v1/time, measured at
// the midpoint of the round trip.
func ClockDrift(ctx context.Context, hc *http.Client, clk clock.Clock, base, token string) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/time", nil)
	if err != nil {
		return 0, fmt.Errorf("time: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	t0 := clk.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("time: %w", err)
	}
	defer resp.Body.Close()
	t1 := clk.Now()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("time: status %d", resp.StatusCode)
	}
	var body struct {
		Now time.Time `json:"now"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, fmt.Errorf("time: %w", err)
	}
	mid := t0.Add(t1.Sub(t0) / 2)
	return mid.Sub(body.Now), nil
}

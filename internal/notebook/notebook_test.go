package notebook

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeRunner answers commands by "name arg1 arg2" key; unknown commands fail.
type fakeRunner struct {
	out   map[string]string
	errs  map[string]bool
	files map[string]string
	globs map[string][]string
	calls []string
}

func (f *fakeRunner) Run(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.calls = append(f.calls, key)
	out, ok := f.out[key]
	if !ok || f.errs[key] {
		return out, errors.New("fake: " + key)
	}
	return out, nil
}

func (f *fakeRunner) ReadFile(p string) ([]byte, error) {
	if s, ok := f.files[p]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}

func (f *fakeRunner) Glob(p string) ([]string, error) { return f.globs[p], nil }

var t0 = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func healthy() Observations {
	return Observations{BootID: "b1", GatewayOK: true, APIOK: true, TailscaleOK: true, GPUOnBus: true,
		SMIOK: true, TempC: 60, BatteryPct: math.NaN()}
}

func kinds(as []Action) []ActionKind {
	var k []ActionKind
	for _, a := range as {
		k = append(k, a.Kind)
	}
	return k
}

func TestDecide(t *testing.T) {
	base := GuardState{BootID: "b1", GPUSeen: true, LastDoctorAt: t0}
	tests := []struct {
		name  string
		state func(GuardState) GuardState
		obs   func(Observations) Observations
		at    time.Duration
		want  []ActionKind
		check func(t *testing.T, s GuardState)
	}{
		{name: "healthy no action"},
		{name: "new boot sends report and resets transient", state: func(s GuardState) GuardState {
			s.BootID, s.NetDownSince, s.HotSince = "b0", t0.Add(-time.Hour), t0.Add(-time.Hour)
			return s
		}, want: []ActionKind{ActBootReport}, check: func(t *testing.T, s GuardState) {
			if !s.NetDownSince.IsZero() || !s.HotSince.IsZero() || s.BootID != "b1" {
				t.Errorf("transient state not reset: %+v", s)
			}
		}},
		{name: "offline 4 min nothing", state: func(s GuardState) GuardState { s.NetDownSince = t0.Add(-4 * time.Minute); return s },
			obs: func(o Observations) Observations { o.GatewayOK = false; return o }},
		{name: "offline 5 min restart network", state: func(s GuardState) GuardState { s.NetDownSince = t0.Add(-5 * time.Minute); return s },
			obs: func(o Observations) Observations { o.GatewayOK = false; return o }, want: []ActionKind{ActRestartNetwork}},
		{name: "offline restart not repeated within 5 min", state: func(s GuardState) GuardState {
			s.NetDownSince, s.NetRestartAt = t0.Add(-8*time.Minute), t0.Add(-3*time.Minute)
			return s
		}, obs: func(o Observations) Observations { o.GatewayOK = false; return o }},
		{name: "api and tailscale down counts as offline", state: func(s GuardState) GuardState { s.NetDownSince = t0.Add(-6 * time.Minute); return s },
			obs: func(o Observations) Observations { o.APIOK, o.TailscaleOK = false, false; return o }, want: []ActionKind{ActRestartNetwork}},
		{name: "api down alone is not offline", state: func(s GuardState) GuardState { s.NetDownSince = t0.Add(-40 * time.Minute); return s },
			obs: func(o Observations) Observations { o.APIOK = false; return o }, check: func(t *testing.T, s GuardState) {
				if !s.NetDownSince.IsZero() {
					t.Error("NetDownSince not cleared")
				}
			}},
		{name: "offline 30 min reboot", state: func(s GuardState) GuardState { s.NetDownSince = t0.Add(-30 * time.Minute); return s },
			obs: func(o Observations) Observations { o.GatewayOK = false; return o }, want: []ActionKind{ActReboot},
			check: func(t *testing.T, s GuardState) {
				if len(s.Reboots) != 1 {
					t.Errorf("reboot not counted: %v", s.Reboots)
				}
			}},
		{name: "reboot budget exhausted only alerts", state: func(s GuardState) GuardState {
			s.NetDownSince = t0.Add(-time.Hour)
			s.Reboots = []time.Time{t0.Add(-23 * time.Hour), t0.Add(-2 * time.Hour), t0.Add(-time.Hour)}
			return s
		}, obs: func(o Observations) Observations { o.GatewayOK = false; return o }, want: []ActionKind{ActAlert}},
		{name: "old reboots expire from budget", state: func(s GuardState) GuardState {
			s.NetDownSince = t0.Add(-time.Hour)
			s.Reboots = []time.Time{t0.Add(-25 * time.Hour), t0.Add(-2 * time.Hour), t0.Add(-time.Hour)}
			return s
		}, obs: func(o Observations) Observations { o.GatewayOK = false; return o }, want: []ActionKind{ActReboot},
			check: func(t *testing.T, s GuardState) {
				if len(s.Reboots) != 3 {
					t.Errorf("want 3 reboots in window, got %v", s.Reboots)
				}
			}},
		{name: "tailscale alone down 5 min", state: func(s GuardState) GuardState { s.TailscaleDownSince = t0.Add(-5 * time.Minute); return s },
			obs: func(o Observations) Observations { o.TailscaleOK = false; return o }, want: []ActionKind{ActRestartTailscale}},
		{name: "nvidia-smi hang restarts worker", obs: func(o Observations) Observations { o.SMIOK, o.TempC = false, math.NaN(); return o },
			want: []ActionKind{ActRestartWorker}},
		{name: "xid restarts worker", obs: func(o Observations) Observations { o.Xid = true; return o }, want: []ActionKind{ActRestartWorker}},
		{name: "xid restart rate limited", state: func(s GuardState) GuardState { s.WorkerRestartAt = t0.Add(-time.Minute); return s },
			obs: func(o Observations) Observations { o.Xid = true; return o }},
		{name: "gpu off bus reboots", obs: func(o Observations) Observations { o.GPUOnBus, o.SMIOK = false, false; return o },
			want: []ActionKind{ActReboot}},
		{name: "gpu never seen does not reboot", state: func(s GuardState) GuardState { s.GPUSeen = false; return s },
			obs: func(o Observations) Observations { o.GPUOnBus, o.SMIOK = false, false; return o }},
		{name: "hot under 5 min waits", state: func(s GuardState) GuardState { s.HotSince = t0.Add(-4 * time.Minute); return s },
			obs: func(o Observations) Observations { o.TempC = 90; return o }},
		{name: "hot 5 min pauses", state: func(s GuardState) GuardState { s.HotSince = t0.Add(-5 * time.Minute); return s },
			obs: func(o Observations) Observations { o.TempC = 90; return o }, want: []ActionKind{ActWritePause},
			check: func(t *testing.T, s GuardState) {
				if !s.Paused {
					t.Error("not paused")
				}
			}},
		{name: "paused stays at 80", state: func(s GuardState) GuardState { s.Paused = true; return s },
			obs: func(o Observations) Observations { o.TempC = 80; return o }},
		{name: "cool resumes", state: func(s GuardState) GuardState { s.Paused = true; return s },
			obs: func(o Observations) Observations { o.TempC = 70; return o }, want: []ActionKind{ActClearPause}},
		{name: "dip to 84 resets hot timer", state: func(s GuardState) GuardState { s.HotSince = t0.Add(-10 * time.Minute); return s },
			obs: func(o Observations) Observations { o.TempC = 84; return o }, check: func(t *testing.T, s GuardState) {
				if !s.HotSince.IsZero() {
					t.Error("HotSince not reset")
				}
			}},
		{name: "on battery alerts", obs: func(o Observations) Observations { o.OnBattery, o.BatteryPct = true, 50; return o },
			want: []ActionKind{ActAlert}},
		{name: "battery low stops", obs: func(o Observations) Observations { o.OnBattery, o.BatteryPct = true, 19; return o },
			want: []ActionKind{ActAlert, ActWriteStop}},
		{name: "stop written once", state: func(s GuardState) GuardState { s.Stopped = true; return s },
			obs: func(o Observations) Observations { o.OnBattery, o.BatteryPct = true, 10; return o }, want: []ActionKind{ActAlert}},
		{name: "mains clears stop", state: func(s GuardState) GuardState { s.Stopped = true; return s }, want: []ActionKind{ActClearStop}},
		{name: "doctor due after 6 h", state: func(s GuardState) GuardState { s.LastDoctorAt = t0.Add(-6 * time.Hour); return s },
			want: []ActionKind{ActRunDoctor}},
		{name: "reboot comes last", state: func(s GuardState) GuardState { s.NetDownSince = t0.Add(-31 * time.Minute); return s },
			obs:  func(o Observations) Observations { o.GatewayOK, o.Xid = false, true; return o },
			want: []ActionKind{ActRestartWorker, ActReboot}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, o := base, healthy()
			if tc.state != nil {
				s = tc.state(s)
			}
			if tc.obs != nil {
				o = tc.obs(o)
			}
			acts, ns := Decide(s, o, t0.Add(tc.at))
			if got := kinds(acts); !slices.Equal(got, tc.want) {
				t.Fatalf("actions = %v, want %v (%v)", got, tc.want, acts)
			}
			if tc.check != nil {
				tc.check(t, ns)
			}
		})
	}
}

func TestDecideOfflineSequence(t *testing.T) {
	s := GuardState{BootID: "b1", LastDoctorAt: t0, GPUSeen: true}
	o := healthy()
	o.GatewayOK = false
	var all []ActionKind
	for m := 0; m <= 31; m++ {
		var acts []Action
		acts, s = Decide(s, o, t0.Add(time.Duration(m)*time.Minute))
		all = append(all, kinds(acts)...)
	}
	// restarts at 5,10,15,20,25 min; reboot at 30; the reboot at 31 is the second.
	want := []ActionKind{ActRestartNetwork, ActRestartNetwork, ActRestartNetwork, ActRestartNetwork, ActRestartNetwork, ActReboot, ActReboot}
	if !slices.Equal(all, want) {
		t.Fatalf("got %v, want %v", all, want)
	}
}

func TestMagicPacket(t *testing.T) {
	p, err := MagicPacket("01:23:45:67:89:ab")
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 102 {
		t.Fatalf("len %d", len(p))
	}
	if !bytes.Equal(p[:6], bytes.Repeat([]byte{0xFF}, 6)) {
		t.Fatal("bad sync stream")
	}
	mac := []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab}
	for i := range 16 {
		if !bytes.Equal(p[6+6*i:12+6*i], mac) {
			t.Fatalf("repetition %d wrong", i)
		}
	}
	if _, err := MagicPacket("01:23:45:67:89:ab:cd:ef"); err == nil {
		t.Fatal("8-byte MAC accepted")
	}
}

func TestParseTailscale(t *testing.T) {
	disabled := `{"Version":"1.80.0","BackendState":"Running","Self":{"HostName":"nb","DNSName":"nb.tail0.ts.net.","Online":true}}`
	st, err := ParseTailscaleStatus(disabled)
	if err != nil {
		t.Fatal(err)
	}
	cs := tailscaleChecks(st, t0)
	if cs[0].Status != Pass || cs[1].Status != Pass {
		t.Fatalf("disabled expiry: %+v", cs)
	}
	expiring := `{"BackendState":"Running","Self":{"Online":true,"KeyExpiry":"2027-05-01T00:00:00Z"}}`
	st, _ = ParseTailscaleStatus(expiring)
	if cs := tailscaleChecks(st, t0); cs[1].Status != Fail || !strings.Contains(cs[1].Reason, "2027-05-01") {
		t.Fatalf("expiring: %+v", cs)
	}
	expired := `{"BackendState":"NeedsLogin","Self":{"Online":false,"Expired":true,"KeyExpiry":"2026-01-01T00:00:00Z"}}`
	st, _ = ParseTailscaleStatus(expired)
	if cs := tailscaleChecks(st, t0); cs[0].Status != Fail || !strings.Contains(cs[1].Reason, "EXPIRED") {
		t.Fatalf("expired: %+v", cs)
	}
}

func TestDoctorParsers(t *testing.T) {
	if c := sshdChecks("port 22\npasswordauthentication no\nkbdinteractiveauthentication no\npubkeyauthentication yes\n"); c.Status != Pass {
		t.Errorf("sshd ok: %+v", c)
	}
	if c := sshdChecks("passwordauthentication yes\npubkeyauthentication yes\n"); c.Status != Fail {
		t.Errorf("sshd password: %+v", c)
	}
	if v := ParseBusctlString(`s "ignore"` + "\n"); v != "ignore" {
		t.Errorf("busctl %q", v)
	}
	if c := logindCheck(map[string]string{"HandleLidSwitch": "suspend", "IdleAction": "ignore"}); c.Status != Fail || !strings.Contains(c.Reason, "HandleLidSwitch") {
		t.Errorf("logind: %+v", c)
	}
	units := MaskedUnits()
	if len(units) != 4 {
		t.Fatalf("mask units %v", units)
	}
	if c := maskedCheck(units, "masked\nmasked\nmasked\nmasked\n"); c.Status != Pass {
		t.Errorf("masked: %+v", c)
	}
	if c := maskedCheck(units, "masked\nstatic\nmasked\nmasked\n"); c.Status != Fail || !strings.Contains(c.Reason, "suspend.target") {
		t.Errorf("not masked: %+v", c)
	}
	if d := nmDevices("wlp2s0:wifi:connected\nenp3s0:ethernet:unavailable\nlo:loopback:connected (externally)\n", "wifi"); !slices.Equal(d, []string{"wlp2s0"}) {
		t.Errorf("nm %v", d)
	}
	wd := watchdogChecks(map[string]string{"RuntimeWatchdogUSec": "30s", "RebootWatchdogUSec": "10min"},
		[]string{"/dev/watchdog", "/dev/watchdog0"}, "Device:        /dev/watchdog0\nIdentity:      iTCO_WDT [version 0]\nTimeout:       30 seconds\n")
	if wd[0].Status != Pass || wd[1].Status != Pass || !strings.Contains(wd[1].Reason, "iTCO_WDT") {
		t.Errorf("watchdog: %+v", wd)
	}
	wd = watchdogChecks(map[string]string{"RuntimeWatchdogUSec": "0"}, []string{"/dev/watchdog0"}, "Identity: Software Watchdog (softdog)\n")
	if wd[0].Status != Fail || wd[1].Status != Warn {
		t.Errorf("softdog: %+v", wd)
	}
	cat := "# /etc/systemd/journald.conf\n[Journal]\n#Storage=auto\n\n# /etc/systemd/journald.conf.d/tradingbot.conf\n[Journal]\nStorage=persistent\nSystemMaxUse=1G\n"
	if EffectiveConf(cat, "Storage") != "persistent" || EffectiveConf(cat, "SystemMaxUse") != "1G" {
		t.Error("EffectiveConf")
	}
	df := "Filesystem     1024-blocks      Used Available Capacity Mounted on\n/dev/nvme0n1p2   490617784 450000000  15617784      97% /\n"
	rows := ParseDF(df)
	if len(rows) != 1 || rows[0].Mount != "/" || rows[0].FreePct > 4 {
		t.Errorf("df %+v", rows)
	}
	if c := holdsCheck([]string{"linux-generic", "nvidia-driver-550"}, "linux-generic\n"); c.Status != Fail || !strings.Contains(c.Reason, "nvidia-driver-550") {
		t.Errorf("holds: %+v", c)
	}
	dump := `Unattended-Upgrade "";
Unattended-Upgrade::Package-Blacklist "";
Unattended-Upgrade::Package-Blacklist:: "linux-image-";
Unattended-Upgrade::Package-Blacklist:: "nvidia-";
Unattended-Upgrade::Automatic-Reboot "false";
`
	if c := unattendedCheck(dump); c.Status != Pass {
		t.Errorf("unattended: %+v", c)
	}
	if c := unattendedCheck(`Unattended-Upgrade::Automatic-Reboot "true";`); c.Status != Fail {
		t.Errorf("unattended reboot: %+v", c)
	}
	if c := luksCheck("part\ncrypt\ndisk\n", ""); c.Status != Warn {
		t.Errorf("luks: %+v", c)
	}
	if c := luksCheck("part\ndisk\n", "# <target name> <source device>\n"); c.Status != Pass {
		t.Errorf("no luks: %+v", c)
	}
	g, err := ParseGPU("NVIDIA GeForce RTX 3060 Laptop GPU, 550.120, 54, 1024, 6144, 37\n")
	if err != nil || g.TempC != 54 || g.MemTotalMB != 6144 || g.Driver != "550.120" {
		t.Errorf("gpu %+v %v", g, err)
	}
	if g, err := ParseGPU("Quadro, 470.1, [N/A], 1, 2, [N/A]"); err != nil || !math.IsNaN(g.TempC) {
		t.Errorf("gpu n/a %+v %v", g, err)
	}
	if gw := ParseDefaultGateway("default via 10.0.0.1 dev wlp2s0 proto dhcp metric 600\n"); gw != "10.0.0.1" { // devconv:allow-ip
		t.Errorf("gateway %q", gw)
	}
	if !CleanShutdown("Stopped target ...\nReached target shutdown.target - System Shutdown.\n") || CleanShutdown("kernel: NVRM: Xid 79\n") {
		t.Error("CleanShutdown")
	}
}

func TestDoctorWithFakeRunner(t *testing.T) {
	f := &fakeRunner{
		out: map[string]string{
			"systemctl is-active tailscaled.service":        "active\n",
			"tailscale status --json":                       `{"BackendState":"Running","Self":{"Online":true,"DNSName":"nb.x.ts.net."}}`,
			"tailscale debug prefs":                         `{"RunSSH":true}`,
			"systemctl is-active earlyoom.service":          "active\n",
			"timedatectl show -p NTPSynchronized -p NTP":    "NTP=yes\nNTPSynchronized=yes\n",
			"systemctl show tb-critic.service -p MemoryMax": "MemoryMax=12884901888\n",
		},
		files: map[string]string{"/proc/sys/kernel/panic": "10\n", "/proc/sys/kernel/panic_on_oops": "1\n"},
	}
	env := Env{}
	rep, err := Doctor(context.Background(), DoctorOptions{Runner: f, Env: &env})
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]Status{}
	for _, c := range rep.Checks {
		status[c.Name] = c.Status
	}
	for name, want := range map[string]Status{
		"tailscaled": Pass, "tailscale backend": Pass, "tailscale key expiry": Pass, "tailscale ssh": Pass,
		"earlyoom": Pass, "time sync": Pass, "tb-critic MemoryMax": Pass, "kernel.panic": Pass,
		"tb-critic": Fail, "gpu": Fail, "api reachable": Fail, "battery charge limit": Pass,
	} {
		if status[name] != want {
			t.Errorf("%s = %s, want %s", name, status[name], want)
		}
	}
	var buf bytes.Buffer
	rep.Print(&buf)
	if !strings.Contains(buf.String(), "PASS  tailscale key expiry") || rep.OK() {
		t.Errorf("print:\n%s", buf.String())
	}
}

func TestHoldCandidates(t *testing.T) {
	list := "linux-generic-hwe-24.04\tii \nlinux-image-generic-hwe-24.04\tii \nlinux-image-6.8.0-49-generic\tii \n" +
		"linux-firmware\tii \nnvidia-driver-550\tii \nlibnvidia-compute-550:amd64\tii \nnvidia-dkms-550\trc \n" +
		"linux-modules-nvidia-550-generic-hwe-24.04\thi \nmintupdate\tii \n"
	got := HoldCandidates(list)
	want := []string{"libnvidia-compute-550", "linux-generic-hwe-24.04", "linux-image-generic-hwe-24.04",
		"linux-modules-nvidia-550-generic-hwe-24.04", "nvidia-driver-550"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestInstallDryRun(t *testing.T) {
	root := t.TempDir()
	f := &fakeRunner{out: map[string]string{
		"dpkg-query -W -f=${Package}\t${db:Status-Abbrev}": "linux-generic\tii \nnvidia-driver-550\tii \n",
		"apt-mark showhold": "linux-generic\n",
	}}
	var out bytes.Buffer
	err := Install(context.Background(), InstallOptions{DryRun: true, Root: root, BinDir: root, Out: &out, Runner: f})
	if err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"[dry-run] run useradd --system --user-group --home-dir /var/lib/tradingbot --shell /usr/sbin/nologin tradingbot",
		"mkdir /var/lib/tradingbot/checkpoints",
		"write /etc/systemd/system/tb-critic.service (644)",
		"write /etc/systemd/system/tb-critic.service.d/10-local.conf",
		"write /etc/systemd/logind.conf.d/tradingbot.conf",
		"write /etc/systemd/system.conf.d/tradingbot-watchdog.conf",
		"run systemctl daemon-reexec",
		"write /etc/sysctl.d/90-tradingbot.conf",
		"write /etc/apt/apt.conf.d/51tradingbot-unattended-upgrades",
		"write /etc/tradingbot/worker.env (640)",
		"write /etc/modules-load.d/tradingbot-softdog.conf",
		"run apt-get install -y earlyoom",
		"run systemctl daemon-reload",
		"run systemctl mask sleep.target suspend.target hibernate.target hybrid-sleep.target",
		"run systemctl enable --now tb-guard.timer",
		"run systemctl enable tb-critic.service",
		"run apt-mark hold nvidia-driver-550",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("dry-run output lacks %q", want)
		}
	}
	// Dry-run writes nothing and runs only read-only queries.
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("dry-run wrote files: %v", entries)
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "id ") && !strings.HasPrefix(c, "dpkg-query") && c != "apt-mark showhold" {
			t.Errorf("dry-run executed %q", c)
		}
	}
}

func TestInstallIdempotentFiles(t *testing.T) {
	root := t.TempDir()
	in := &installer{o: InstallOptions{Root: root, Out: &bytes.Buffer{}}}
	if ch, err := in.writeFile("/etc/x.conf", []byte("a"), 0o644); err != nil || !ch {
		t.Fatalf("first write: %v %v", ch, err)
	}
	if ch, err := in.writeFile("/etc/x.conf", []byte("a"), 0o644); err != nil || ch {
		t.Fatalf("second write changed=%v err=%v", ch, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "etc/x.conf")); string(b) != "a" {
		t.Fatal("content")
	}
}

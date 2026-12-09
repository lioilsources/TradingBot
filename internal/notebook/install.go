package notebook

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	notebookfiles "github.com/lioilsources/TradingBot/deploy/notebook"
)

// InstallOptions configures `tb notebook install`.
type InstallOptions struct {
	DryRun  bool      // print every action, change nothing
	Root    string    // filesystem root for written files, default "/" (tests)
	User    string    // worker user, default tradingbot
	RepoDir string    // repo checkout, default /opt/tradingbot
	BinDir  string    // dir with built tb and tb-guard, default dir of the running binary
	Out     io.Writer // default os.Stdout
	Runner  Runner    // default ExecRunner
}

// installFile maps an embedded file to its system path.
type installFile struct {
	src, dst string
	mode     fs.FileMode
	onChange []string // command to run if the file changed (one per file)
}

var installFiles = []installFile{
	{"tb-critic.service", "/etc/systemd/system/tb-critic.service", 0o644, nil},
	{"tb-guard.service", "/etc/systemd/system/tb-guard.service", 0o644, nil},
	{"tb-guard.timer", "/etc/systemd/system/tb-guard.timer", 0o644, nil},
	{"logind-tradingbot.conf", "/etc/systemd/logind.conf.d/tradingbot.conf", 0o644, nil}, // applied on reboot
	{"ssh-oom.conf", "/etc/systemd/system/ssh.service.d/tradingbot-oom.conf", 0o644, nil},
	{"tailscaled-oom.conf", "/etc/systemd/system/tailscaled.service.d/tradingbot-oom.conf", 0o644, nil},
	{"system-watchdog.conf", "/etc/systemd/system.conf.d/tradingbot-watchdog.conf", 0o644, []string{"systemctl", "daemon-reexec"}},
	{"sysctl-tradingbot.conf", "/etc/sysctl.d/90-tradingbot.conf", 0o644, []string{"sysctl", "-p", "/etc/sysctl.d/90-tradingbot.conf"}},
	{"journald-tradingbot.conf", "/etc/systemd/journald.conf.d/tradingbot.conf", 0o644, []string{"systemctl", "restart", "systemd-journald"}},
	{"nm-wifi-powersave.conf", "/etc/NetworkManager/conf.d/tradingbot-wifi-powersave.conf", 0o644, []string{"systemctl", "reload", "NetworkManager"}},
	{"earlyoom", "/etc/default/earlyoom", 0o644, []string{"systemctl", "restart", "earlyoom"}},
	{"unattended-upgrades-tradingbot.conf", "/etc/apt/apt.conf.d/51tradingbot-unattended-upgrades", 0o644, nil},
}

const (
	varDir    = "/var/lib/tradingbot"
	etcDir    = "/etc/tradingbot"
	binTarget = "/usr/local/bin"
)

type installer struct {
	o       InstallOptions
	ctx     context.Context
	changed int
}

// Install copies deploy/notebook to its system paths and enables the services.
// Idempotent: unchanged files are not rewritten. Requires root unless DryRun.
func Install(ctx context.Context, o InstallOptions) error {
	if o.Root == "" {
		o.Root = "/"
	}
	if o.User == "" {
		o.User = "tradingbot"
	}
	if o.RepoDir == "" {
		o.RepoDir = "/opt/tradingbot"
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Runner == nil {
		o.Runner = ExecRunner{}
	}
	if o.BinDir == "" {
		if exe, err := os.Executable(); err == nil {
			o.BinDir = filepath.Dir(exe)
		}
	}
	if !o.DryRun && os.Geteuid() != 0 {
		return fmt.Errorf("notebook install: must run as root (sudo), or use --dry-run")
	}
	in := &installer{o: o, ctx: ctx}
	return in.run()
}

func (in *installer) path(p string) string { return filepath.Join(in.o.Root, p) }

func (in *installer) say(format string, a ...any) {
	prefix := ""
	if in.o.DryRun {
		prefix = "[dry-run] "
	}
	fmt.Fprintf(in.o.Out, prefix+format+"\n", a...)
}

// exec runs a mutating command (printed only in dry-run).
func (in *installer) exec(name string, args ...string) error {
	in.say("run %s %s", name, strings.Join(args, " "))
	if in.o.DryRun {
		return nil
	}
	if _, err := in.o.Runner.Run(in.ctx, 10*time.Minute, name, args...); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	return nil
}

// query runs a read-only command (also in dry-run).
func (in *installer) query(name string, args ...string) (string, error) {
	return in.o.Runner.Run(in.ctx, 0, name, args...)
}

func (in *installer) run() error {
	steps := []func() error{
		in.ensureUser,
		in.ensureDirs,
		in.writeFiles,
		in.installBinaries,
		in.ensureWatchdogDevice,
		in.ensureEarlyoom,
		func() error { return in.exec("systemctl", "daemon-reload") },
		in.maskSleep,
		in.enableUnits,
		in.holdPackages,
	}
	for _, s := range steps {
		if err := s(); err != nil {
			return err
		}
	}
	in.say("done: %d file(s) changed", in.changed)
	in.say("next: fill %s, reboot once (logind, OOMScoreAdjust), then `tb doctor notebook`", WorkerEnvPath)
	return nil
}

func (in *installer) ensureUser() error {
	if _, err := in.query("id", "-u", in.o.User); err == nil {
		in.say("user %s exists", in.o.User)
		return nil
	}
	return in.exec("useradd", "--system", "--user-group", "--home-dir", varDir,
		"--shell", "/usr/sbin/nologin", in.o.User)
}

func (in *installer) ensureDirs() error {
	for _, d := range []struct {
		path  string
		mode  fs.FileMode
		owner string
	}{
		{varDir, 0o750, in.o.User},
		{varDir + "/checkpoints", 0o750, in.o.User},
		{etcDir, 0o750, "root"},
	} {
		in.say("mkdir %s (%o, %s)", d.path, d.mode, d.owner)
		if in.o.DryRun {
			continue
		}
		p := in.path(d.path)
		if err := os.MkdirAll(p, d.mode); err != nil {
			return fmt.Errorf("install: mkdir %s: %w", p, err)
		}
		if err := os.Chmod(p, d.mode); err != nil {
			return fmt.Errorf("install: chmod %s: %w", p, err)
		}
		uid, gid := in.ids(d.owner)
		if d.path == etcDir {
			_, gid = in.ids(in.o.User) // root:tradingbot so the worker can read worker.env
		}
		if err := os.Chown(p, uid, gid); err != nil {
			return fmt.Errorf("install: chown %s: %w", p, err)
		}
	}
	return nil
}

// ids resolves a user to uid and its primary gid (0,0 when unknown).
func (in *installer) ids(name string) (int, int) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return uid, gid
}

// localDropIn is the per-machine override of tb-critic.service.
func (in *installer) localDropIn() []byte {
	return fmt.Appendf(nil, "# Written by `tb notebook install`; per-machine values.\n[Service]\nUser=%s\nGroup=%s\nWorkingDirectory=%s\n",
		in.o.User, in.o.User, filepath.Join(in.o.RepoDir, "py"))
}

// writeFile writes data to dst when it differs; reports whether it changed.
func (in *installer) writeFile(dst string, data []byte, mode fs.FileMode) (bool, error) {
	p := in.path(dst)
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, data) {
		in.say("unchanged %s", dst)
		return false, nil
	}
	in.say("write %s (%o)", dst, mode)
	in.changed++
	if in.o.DryRun {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return false, fmt.Errorf("install: mkdir %s: %w", filepath.Dir(p), err)
	}
	tmp := p + ".tb-tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return false, fmt.Errorf("install: write %s: %w", p, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return false, fmt.Errorf("install: rename %s: %w", p, err)
	}
	return true, nil
}

func (in *installer) writeFiles() error {
	for _, f := range installFiles {
		data, err := notebookfiles.FS.ReadFile(f.src)
		if err != nil {
			return fmt.Errorf("install: embedded %s: %w", f.src, err)
		}
		changed, err := in.writeFile(f.dst, data, f.mode)
		if err != nil {
			return err
		}
		if changed && f.onChange != nil {
			// Missing services (e.g. NetworkManager reload) must not abort install.
			if err := in.exec(f.onChange[0], f.onChange[1:]...); err != nil {
				in.say("warn: %v", err)
			}
		}
	}
	if _, err := in.writeFile("/etc/systemd/system/tb-critic.service.d/10-local.conf", in.localDropIn(), 0o644); err != nil {
		return err
	}
	// worker.env holds the token: copy the example only once, never overwrite.
	env := etcDir + "/worker.env"
	if _, err := os.Stat(in.path(env)); err == nil {
		in.say("keep existing %s", env)
		return nil
	}
	data, err := notebookfiles.FS.ReadFile("worker.env.example")
	if err != nil {
		return fmt.Errorf("install: embedded worker.env.example: %w", err)
	}
	if _, err := in.writeFile(env, data, 0o640); err != nil {
		return err
	}
	if !in.o.DryRun {
		_, gid := in.ids(in.o.User)
		if err := os.Chown(in.path(env), 0, gid); err != nil {
			return fmt.Errorf("install: chown %s: %w", env, err)
		}
	}
	return nil
}

func (in *installer) installBinaries() error {
	for _, name := range []string{"tb", "tb-guard"} {
		src := filepath.Join(in.o.BinDir, name)
		data, err := os.ReadFile(src)
		if err != nil {
			in.say("warn: %s not found next to tb; build it: go build -o %s/%s ./cmd/%s", src, binTarget, name, name)
			continue
		}
		if _, err := in.writeFile(binTarget+"/"+name, data, 0o755); err != nil {
			return err
		}
	}
	if _, err := os.Stat(in.path(binTarget + "/uv")); err != nil {
		in.say("warn: %s/uv missing; install uv system-wide there (see deploy/notebook/README.md)", binTarget)
	}
	return nil
}

func (in *installer) ensureWatchdogDevice() error {
	if devs, _ := in.o.Runner.Glob("/dev/watchdog*"); len(devs) > 0 {
		in.say("watchdog device present: %s", strings.Join(devs, " "))
		return nil
	}
	data, err := notebookfiles.FS.ReadFile("softdog.conf")
	if err != nil {
		return fmt.Errorf("install: embedded softdog.conf: %w", err)
	}
	if _, err := in.writeFile("/etc/modules-load.d/tradingbot-softdog.conf", data, 0o644); err != nil {
		return err
	}
	return in.exec("modprobe", "softdog")
}

func (in *installer) ensureEarlyoom() error {
	if out, err := in.query("dpkg-query", "-W", "-f=${db:Status-Abbrev}", "earlyoom"); err == nil && strings.HasPrefix(out, "ii") {
		in.say("earlyoom installed")
		return nil
	}
	return in.exec("apt-get", "install", "-y", "earlyoom")
}

// MaskedUnits lists the sleep targets from deploy/notebook/mask-units.txt.
func MaskedUnits() []string {
	data, _ := notebookfiles.FS.ReadFile("mask-units.txt")
	var units []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
			units = append(units, l)
		}
	}
	return units
}

func (in *installer) maskSleep() error {
	return in.exec("systemctl", append([]string{"mask"}, MaskedUnits()...)...)
}

func (in *installer) enableUnits() error {
	if err := in.exec("systemctl", "enable", "--now", "earlyoom.service"); err != nil {
		return err
	}
	if err := in.exec("systemctl", "enable", "--now", "tb-guard.timer"); err != nil {
		return err
	}
	if err := in.exec("systemctl", "enable", "tb-critic.service"); err != nil {
		return err
	}
	// Start the worker only once worker.env carries a real token.
	env, _ := os.ReadFile(in.path(etcDir + "/worker.env"))
	if tok := kv(string(env))["WORKER_TOKEN"]; tok == "" || tok == "changeme" {
		in.say("tb-critic enabled but not started: set WORKER_TOKEN in %s, then systemctl start tb-critic", WorkerEnvPath)
		return nil
	}
	return in.exec("systemctl", "restart", "tb-critic.service")
}

// holdPattern selects the kernel and NVIDIA packages whose automatic upgrade
// can leave the machine without a GPU module (see README).
var holdPattern = regexp.MustCompile(`^(` +
	`linux-(generic|image-generic|headers-generic|signed-generic|signed-image-generic)(-hwe-[0-9.]+)?` +
	`|linux-modules-nvidia-.*` +
	`|linux-objects-nvidia-.*` +
	`|linux-signatures-nvidia-.*` +
	`|nvidia-.*` +
	`|libnvidia-.*` +
	`|xserver-xorg-video-nvidia-.*` +
	`)$`)

// HoldCandidates returns installed packages that should be on apt-mark hold,
// from `dpkg-query -W -f='${Package}\t${db:Status-Abbrev}\n'` output.
func HoldCandidates(dpkgList string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(dpkgList))
	for sc.Scan() {
		name, status, ok := strings.Cut(sc.Text(), "\t")
		name = strings.TrimSpace(name)
		if !ok || !strings.HasPrefix(status, "ii") && !strings.HasPrefix(status, "hi") {
			continue
		}
		name, _, _ = strings.Cut(name, ":") // drop :amd64
		if holdPattern.MatchString(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (in *installer) wantedHolds() ([]string, error) {
	out, err := in.query("dpkg-query", "-W", "-f=${Package}\t${db:Status-Abbrev}\n")
	if err != nil {
		return nil, fmt.Errorf("install: dpkg-query: %w", err)
	}
	return HoldCandidates(out), nil
}

func (in *installer) holdPackages() error {
	want, err := in.wantedHolds()
	if err != nil {
		return err
	}
	held, _ := in.query("apt-mark", "showhold")
	missing := missingHolds(want, held)
	if len(missing) == 0 {
		in.say("apt holds in place (%d)", len(want))
		return nil
	}
	return in.exec("apt-mark", append([]string{"hold"}, missing...)...)
}

func missingHolds(want []string, showhold string) []string {
	held := map[string]bool{}
	for _, l := range strings.Fields(showhold) {
		n, _, _ := strings.Cut(l, ":")
		held[n] = true
	}
	var missing []string
	for _, w := range want {
		if !held[w] {
			missing = append(missing, w)
		}
	}
	return missing
}

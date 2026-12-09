package notebook

import (
	"math"
	"time"
)

// Guard thresholds (plan ch. 18, "Hlídač tb-guard").
const (
	NetRestartAfter    = 5 * time.Minute
	NetRebootAfter     = 30 * time.Minute
	HotAbove           = 85.0
	CoolBelow          = 75.0
	HotFor             = 5 * time.Minute
	BatteryStopBelow   = 20.0
	MaxReboots         = 3
	RebootWindow       = 24 * time.Hour
	DoctorEvery        = 6 * time.Hour
	WorkerRestartPause = 3 * time.Minute // Xid lines stay in the -2min window for 2 ticks
)

// ActionKind is something the guard does after a tick.
type ActionKind string

const (
	ActRestartNetwork   ActionKind = "restart_network" // NetworkManager + tailscaled
	ActRestartTailscale ActionKind = "restart_tailscaled"
	ActRestartWorker    ActionKind = "restart_worker"
	ActReboot           ActionKind = "reboot"
	ActWritePause       ActionKind = "write_pause"
	ActClearPause       ActionKind = "clear_pause"
	ActWriteStop        ActionKind = "write_stop"
	ActClearStop        ActionKind = "clear_stop"
	ActRunDoctor        ActionKind = "run_doctor"
	ActBootReport       ActionKind = "boot_report"
	ActAlert            ActionKind = "alert" // reported in the heartbeat only
)

// Action is one decision with its reason.
type Action struct {
	Kind   ActionKind `json:"kind"`
	Reason string     `json:"reason"`
}

// GuardState persists between ticks in /var/lib/tradingbot/guard.json.
type GuardState struct {
	BootID             string      `json:"boot_id"`
	NetDownSince       time.Time   `json:"net_down_since,omitzero"`
	NetRestartAt       time.Time   `json:"net_restart_at,omitzero"`
	TailscaleDownSince time.Time   `json:"tailscale_down_since,omitzero"`
	TailscaleRestartAt time.Time   `json:"tailscale_restart_at,omitzero"`
	HotSince           time.Time   `json:"hot_since,omitzero"`
	WorkerRestartAt    time.Time   `json:"worker_restart_at,omitzero"`
	Paused             bool        `json:"paused"`  // we wrote the pause flag
	Stopped            bool        `json:"stopped"` // we wrote the stop flag
	GPUSeen            bool        `json:"gpu_seen"`
	Reboots            []time.Time `json:"reboots"` // forced reboots, last 24 h
	LastDoctorAt       time.Time   `json:"last_doctor_at,omitzero"`
	LastDoctor         *Summary    `json:"last_doctor,omitempty"`
}

// Observations is what one tick saw on the host.
type Observations struct {
	BootID      string  `json:"boot_id"`
	GatewayOK   bool    `json:"gateway_ok"`
	APIOK       bool    `json:"api_ok"`
	TailscaleOK bool    `json:"tailscale_ok"` // tailscaled active and BackendState Running
	GPUOnBus    bool    `json:"gpu_on_bus"`   // lspci shows an NVIDIA device
	SMIOK       bool    `json:"smi_ok"`       // nvidia-smi answered within 10 s
	Xid         bool    `json:"xid"`          // NVRM Xid in the kernel log (last 2 min)
	TempC       float64 `json:"temp_c"`       // NaN when unknown
	OnBattery   bool    `json:"on_battery"`
	BatteryPct  float64 `json:"battery_pct"` // NaN when no battery
}

// Decide is the whole guard policy: pure, no I/O, no wall clock.
func Decide(s GuardState, o Observations, now time.Time) ([]Action, GuardState) {
	var acts []Action
	add := func(k ActionKind, why string) { acts = append(acts, Action{k, why}) }

	// New boot: everything transient starts over; send boot_report.
	if o.BootID != s.BootID {
		if s.BootID != "" || o.BootID != "" {
			add(ActBootReport, "boot_id changed")
		}
		s = GuardState{BootID: o.BootID, Paused: s.Paused, Stopped: s.Stopped, GPUSeen: s.GPUSeen,
			Reboots: s.Reboots, LastDoctorAt: s.LastDoctorAt, LastDoctor: s.LastDoctor}
	}

	// Reboot budget: at most MaxReboots in RebootWindow.
	var recent []time.Time
	for _, t := range s.Reboots {
		if now.Sub(t) < RebootWindow {
			recent = append(recent, t)
		}
	}
	s.Reboots = recent
	rebootWhy := ""
	wantReboot := func(why string) {
		if rebootWhy == "" {
			rebootWhy = why
		}
	}

	// Network: offline = no gateway, or neither the API nor Tailscale works.
	offline := !o.GatewayOK || (!o.APIOK && !o.TailscaleOK)
	if offline {
		if s.NetDownSince.IsZero() {
			s.NetDownSince = now
		}
		down := now.Sub(s.NetDownSince)
		if down >= NetRebootAfter {
			wantReboot("offline " + down.Round(time.Minute).String())
		} else if down >= NetRestartAfter && now.Sub(s.NetRestartAt) >= NetRestartAfter {
			add(ActRestartNetwork, "offline "+down.Round(time.Minute).String())
			s.NetRestartAt = now
		}
	} else {
		s.NetDownSince, s.NetRestartAt = time.Time{}, time.Time{}
	}
	// Tailscale alone down while the LAN works: restart only tailscaled.
	if !o.TailscaleOK && !offline {
		if s.TailscaleDownSince.IsZero() {
			s.TailscaleDownSince = now
		}
		if now.Sub(s.TailscaleDownSince) >= NetRestartAfter && now.Sub(s.TailscaleRestartAt) >= NetRestartAfter {
			add(ActRestartTailscale, "tailscale down "+now.Sub(s.TailscaleDownSince).Round(time.Minute).String())
			s.TailscaleRestartAt = now
		}
	} else if o.TailscaleOK {
		s.TailscaleDownSince, s.TailscaleRestartAt = time.Time{}, time.Time{}
	}

	// GPU.
	if o.GPUOnBus {
		s.GPUSeen = true
		if (!o.SMIOK || o.Xid) && now.Sub(s.WorkerRestartAt) >= WorkerRestartPause {
			why := "nvidia-smi timeout/error"
			if o.Xid {
				why = "NVRM Xid in kernel log"
			}
			add(ActRestartWorker, why)
			s.WorkerRestartAt = now
		}
	} else if s.GPUSeen {
		wantReboot("GPU fell off the bus")
	}

	// Temperature: pause above 85 °C for 5 min, resume below 75 °C.
	if !math.IsNaN(o.TempC) {
		switch {
		case o.TempC > HotAbove:
			if s.HotSince.IsZero() {
				s.HotSince = now
			}
			if !s.Paused && now.Sub(s.HotSince) >= HotFor {
				add(ActWritePause, "GPU hot")
				s.Paused = true
			}
		case o.TempC < CoolBelow:
			s.HotSince = time.Time{}
			if s.Paused {
				add(ActClearPause, "GPU cooled down")
				s.Paused = false
			}
		default:
			s.HotSince = time.Time{}
		}
	}

	// Power.
	if o.OnBattery {
		add(ActAlert, "on battery")
		if !math.IsNaN(o.BatteryPct) && o.BatteryPct < BatteryStopBelow && !s.Stopped {
			add(ActWriteStop, "battery low")
			s.Stopped = true
		}
	} else if s.Stopped {
		add(ActClearStop, "back on mains")
		s.Stopped = false
	}

	if s.LastDoctorAt.IsZero() || now.Sub(s.LastDoctorAt) >= DoctorEvery {
		add(ActRunDoctor, "doctor due")
		s.LastDoctorAt = now
	}

	// Reboot last, so the heartbeat carrying the reason goes out first.
	if rebootWhy != "" {
		if len(s.Reboots) >= MaxReboots {
			add(ActAlert, "reboot suppressed ("+rebootWhy+"): budget of 3 per 24 h used")
		} else {
			s.Reboots = append(s.Reboots, now)
			add(ActReboot, rebootWhy)
		}
	}
	return acts, s
}

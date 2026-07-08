// Package app is the Wails-bound backend layer. It replaces the Bubble Tea
// state machine: instead of a tea.Program pulling tick messages, App owns a
// ticker goroutine that pushes tracker state to the frontend via Wails
// events, and exposes plain methods the React frontend calls directly.
package app

import (
	"context"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"stasis/internal/procutil"
	"stasis/internal/tracker"
	"stasis/internal/tray"
)

const (
	pollInterval  = 1 * time.Second
	ignoreForTime = 5 * time.Minute
)

// defaultTrackNames lists process names auto-selected for tracking when the
// picker loads, case-insensitive substring match against procutil.Info.Name.
var defaultTrackNames = []string{"mysqld", "mariadbd", "mysql"}

// App is bound to the Wails frontend: every exported method is callable
// from JS, and ctx (once startup runs) lets it emit events back to it.
type App struct {
	ctx         context.Context
	tracker     *tracker.Tracker
	limit       uint64
	systemTotal uint64
}

// New creates an App with the given per-process memory threshold and
// system-wide reserve, both in bytes. The system-wide ceiling is computed
// as (total physical RAM - reserveBytes): tracked processes get paused,
// largest first, if total system usage climbs past that, so the app can
// arrest their growth before the kernel's OOM killer has to step in. If
// the system memory total can't be read, the system-wide check is simply
// disabled (per-process limits still work).
func New(limitBytes, reserveBytes uint64) *App {
	t := tracker.New(limitBytes)
	var total uint64
	if stat, err := procutil.SystemMemory(); err == nil {
		total = stat.Total
		if reserveBytes < total {
			t.SystemLimit = total - reserveBytes
		}
	}
	return &App{tracker: t, limit: limitBytes, systemTotal: total}
}

// Startup is a Wails lifecycle hook: it stores ctx, immediately tracks any
// already-running default-matched processes (so monitoring is on before the
// user ever opens the window), and starts the poll ticker. Runs once,
// before the frontend is shown.
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx
	a.autoTrackDefaults()
	go a.pollLoop()
}

// autoTrackDefaults scans running processes and starts tracking any that
// match defaultTrackNames and aren't already tracked. Called on startup and
// periodically from pollLoop so monitoring stays on even if the matched
// process (e.g. mysqld) restarts under a new PID later.
func (a *App) autoTrackDefaults() {
	infos, err := procutil.ListProcesses()
	if err != nil {
		return
	}
	for _, info := range infos {
		if a.IsDefaultTracked(info.Name) {
			a.tracker.Add(info)
		}
	}
}

// Shutdown is a Wails lifecycle hook: it resumes every paused process so
// the app never leaves one permanently frozen in the background, mirroring
// the TUI's Ctrl+C handler / OS-signal handler / dashboard-quit handler,
// which are consolidated here into a single call site.
func (a *App) Shutdown(ctx context.Context) {
	a.tracker.ResumeAllPaused()
}

// autoTrackRescanEvery controls how often pollLoop rescans for new
// default-matched processes (e.g. mysqld restarting under a new PID),
// relative to pollInterval. RSS refresh for already-tracked PIDs still
// happens every tick; this is just the cheaper "did a default process
// reappear" check, done less often since it's a full process-list scan.
const autoTrackRescanEvery = 5

// pollLoop re-reads tracked-process memory every pollInterval and pushes
// the result to the frontend, replacing the TUI's tick->refresh->re-tick
// tea.Cmd chain with a plain ticker goroutine. It also periodically
// rescans for default-matched processes so monitoring stays on even if
// they restart under a new PID.
func (a *App) pollLoop() {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	tick := 0
	for range ticker.C {
		tick++
		if tick%autoTrackRescanEvery == 0 {
			a.autoTrackDefaults()
		}
		alerts := a.tracker.Refresh()
		list := a.tracker.List()
		runtime.EventsEmit(a.ctx, "tracker:update", list)
		for _, alert := range alerts {
			runtime.EventsEmit(a.ctx, "tracker:alert", alert)
		}
		tray.PushTracked(toTraySummaries(list))
		if stat, err := procutil.SystemMemory(); err == nil {
			runtime.EventsEmit(a.ctx, "system:update", stat.Used)
		}
	}
}

func toTraySummaries(list []tracker.Tracked) []tray.ProcSummary {
	out := make([]tray.ProcSummary, len(list))
	for i, t := range list {
		out[i] = tray.ProcSummary{Name: t.Info.Name, RSS: t.Info.RSS}
	}
	return out
}

// DefaultTrackNames returns the process-name patterns the frontend should
// pre-check in the picker (substring match, case-insensitive).
func (a *App) DefaultTrackNames() []string {
	return defaultTrackNames
}

// IsDefaultTracked reports whether name matches one of DefaultTrackNames.
func (a *App) IsDefaultTracked(name string) bool {
	lower := strings.ToLower(name)
	for _, want := range defaultTrackNames {
		if strings.Contains(lower, want) {
			return true
		}
	}
	return false
}

// ListProcesses returns every running process, heaviest-RSS first.
func (a *App) ListProcesses() ([]procutil.Info, error) {
	return procutil.ListProcesses()
}

// StartMonitoring begins tracking the given PIDs. Looks up each PID's
// current info via a fresh scan so the tracker has an accurate starting
// snapshot even if the picker's list is slightly stale.
func (a *App) StartMonitoring(pids []int32) error {
	infos, err := procutil.ListProcesses()
	if err != nil {
		return err
	}
	byPID := make(map[int32]procutil.Info, len(infos))
	for _, info := range infos {
		byPID[info.PID] = info
	}
	for _, pid := range pids {
		if info, ok := byPID[pid]; ok {
			a.tracker.Add(info)
		}
	}
	return nil
}

// GetTracked returns a snapshot of currently tracked processes.
func (a *App) GetTracked() []tracker.Tracked {
	return a.tracker.List()
}

// Continue resumes a paused process and clears its paused state.
func (a *App) Continue(pid int32) {
	a.tracker.Continue(pid)
}

// Kill terminates a process and stops tracking it.
func (a *App) Kill(pid int32) {
	a.tracker.Kill(pid)
}

// IgnoreFor resumes a paused process and snoozes further alerts for it for
// a fixed window, matching the TUI's hardcoded 5-minute ignore duration.
func (a *App) IgnoreFor(pid int32) {
	a.tracker.IgnoreFor(pid, ignoreForTime)
}

// GetLimitBytes returns the configured per-process memory threshold, in bytes.
func (a *App) GetLimitBytes() uint64 {
	return a.limit
}

// GetSystemLimitBytes returns the total-system-memory ceiling, in bytes
// (0 if disabled, e.g. system memory total couldn't be read at startup).
func (a *App) GetSystemLimitBytes() uint64 {
	return a.tracker.SystemLimit
}

// GetSystemTotalBytes returns total physical RAM, in bytes, as detected at
// startup.
func (a *App) GetSystemTotalBytes() uint64 {
	return a.systemTotal
}

// GetSystemUsedBytes returns current system-wide memory usage, in bytes.
func (a *App) GetSystemUsedBytes() uint64 {
	stat, err := procutil.SystemMemory()
	if err != nil {
		return 0
	}
	return stat.Used
}

// PollIntervalSeconds returns the poll interval, in seconds, for display.
func (a *App) PollIntervalSeconds() float64 {
	return pollInterval.Seconds()
}

// Package app is the Wails-bound backend layer. It replaces the Bubble Tea
// state machine: instead of a tea.Program pulling tick messages, App owns a
// ticker goroutine that pushes tracker state to the frontend via Wails
// events, and exposes plain methods the React frontend calls directly.
package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"stasis/internal/config"
	"stasis/internal/procutil"
	"stasis/internal/tracker"
	"stasis/internal/tray"
)

const (
	pollInterval  = 1 * time.Second
	ignoreForTime = 5 * time.Minute
)

// defaultWatchedNames seeds the watched-name set on first run (no config
// file yet). After that, the persisted config is the source of truth —
// the user can uncheck these in the picker like anything else.
var defaultWatchedNames = []string{"mysqld", "mariadbd", "mysql"}

// App is bound to the Wails frontend: every exported method is callable
// from JS, and ctx (once startup runs) lets it emit events back to it.
type App struct {
	ctx         context.Context
	tracker     *tracker.Tracker
	limit       uint64
	systemTotal uint64

	namesMu      sync.Mutex
	watchedNames map[string]bool // lowercased exact process names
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
	return &App{tracker: t, limit: limitBytes, systemTotal: total, watchedNames: make(map[string]bool)}
}

// Startup is a Wails lifecycle hook: it loads the persisted watched-name
// list (seeding it on first run), immediately tracks any already-running
// processes that match (so monitoring is on before the user ever opens the
// window), and starts the poll ticker. Runs once, before the frontend is
// shown.
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx

	names := defaultWatchedNames
	if cfg, err := config.Load(); err == nil && len(cfg.WatchedNames) > 0 {
		names = cfg.WatchedNames
	}
	a.namesMu.Lock()
	for _, n := range names {
		a.watchedNames[strings.ToLower(n)] = true
	}
	a.namesMu.Unlock()

	a.autoTrackWatched()
	go a.pollLoop()
}

// autoTrackWatched scans running processes and starts tracking any whose
// name (case-insensitive, exact) is in the watched set and aren't already
// tracked. Called on startup and periodically from pollLoop so monitoring
// stays on even if a watched process (e.g. mysqld) restarts under a new
// PID later.
func (a *App) autoTrackWatched() {
	infos, err := procutil.ListProcesses()
	if err != nil {
		return
	}
	a.namesMu.Lock()
	defer a.namesMu.Unlock()
	for _, info := range infos {
		if a.watchedNames[strings.ToLower(info.Name)] {
			a.tracker.Add(info)
		}
	}
}

// GetWatchedNames returns the set of process names currently being
// watched, i.e. auto-tracked whenever a matching process is running.
func (a *App) GetWatchedNames() []string {
	a.namesMu.Lock()
	defer a.namesMu.Unlock()
	out := make([]string, 0, len(a.watchedNames))
	for n := range a.watchedNames {
		out = append(out, n)
	}
	return out
}

// SetWatchedNames replaces the watched-name set, persists it, stops
// tracking (resuming/uncapping first) any currently-tracked process whose
// name was removed, and immediately starts tracking any currently-running
// process matching a newly added name.
func (a *App) SetWatchedNames(names []string) error {
	next := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			next[n] = true
		}
	}

	a.namesMu.Lock()
	removed := make([]string, 0)
	for n := range a.watchedNames {
		if !next[n] {
			removed = append(removed, n)
		}
	}
	a.watchedNames = next
	a.namesMu.Unlock()

	for _, n := range removed {
		a.tracker.RemoveByName(n)
	}
	a.autoTrackWatched()

	list := make([]string, 0, len(next))
	for n := range next {
		list = append(list, n)
	}
	return config.Save(config.Config{WatchedNames: list})
}

// Shutdown is a Wails lifecycle hook: it resumes every paused process so
// the app never leaves one permanently frozen in the background, mirroring
// the TUI's Ctrl+C handler / OS-signal handler / dashboard-quit handler,
// which are consolidated here into a single call site.
func (a *App) Shutdown(ctx context.Context) {
	a.tracker.ResumeAllPaused()
}

// autoTrackRescanEvery controls how often pollLoop rescans for new
// watched-name matches (e.g. mysqld restarting under a new PID), relative
// to pollInterval. RSS refresh for already-tracked PIDs still happens
// every tick; this is just the cheaper "did a watched process reappear"
// check, done less often since it's a full process-list scan.
const autoTrackRescanEvery = 5

// pollLoop re-reads tracked-process memory every pollInterval and pushes
// the result to the frontend, replacing the TUI's tick->refresh->re-tick
// tea.Cmd chain with a plain ticker goroutine. It also periodically
// rescans for watched-name matches so monitoring stays on even if they
// restart under a new PID.
func (a *App) pollLoop() {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	tick := 0
	for range ticker.C {
		tick++
		if tick%autoTrackRescanEvery == 0 {
			a.autoTrackWatched()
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

// ListProcesses returns every running process, heaviest-RSS first.
func (a *App) ListProcesses() ([]procutil.Info, error) {
	return procutil.ListProcesses()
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

// CapMemoryGroupGB caps every currently-tracked process named name at a
// combined ceiling of capGB gigabytes via a shared cgroup (see
// internal/cgroup), and lets them keep running instead of freezing them
// with SIGSTOP — for processes doing legitimate heavy work (like a large
// DB import, or a pile of editor windows) that shouldn't be paused
// outright, just bounded as a group.
func (a *App) CapMemoryGroupGB(name string, capGB float64) error {
	return a.tracker.CapGroup(name, uint64(capGB*1024*1024*1024))
}

// UncapMemoryGroup removes a group's cgroup memory cap, returning its
// processes to plain threshold-based tracking.
func (a *App) UncapMemoryGroup(name string) error {
	return a.tracker.UncapGroup(name)
}

// EnterImportMode protects name (full RAM, never paused/capped/killed) and
// caps every other tracked group at othersCapGB each, so the kernel reclaims
// their memory for a heavy job like a large DB import.
func (a *App) EnterImportMode(name string, othersCapGB float64) error {
	return a.tracker.EnterImportMode(name, uint64(othersCapGB*1024*1024*1024))
}

// ExitImportMode ends import mode: restores the other groups and caps name at
// normalCapGB, its normal off-import ceiling.
func (a *App) ExitImportMode(name string, normalCapGB float64) error {
	return a.tracker.ExitImportMode(name, uint64(normalCapGB*1024*1024*1024))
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

// Package app is the Wails-bound backend layer. It replaces the Bubble Tea
// state machine: instead of a tea.Program pulling tick messages, App owns a
// ticker goroutine that pushes tracker state to the frontend via Wails
// events, and exposes plain methods the React frontend calls directly.
package app

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"stasis/internal/cgroup"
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

// defaultStopCommands / defaultStartCommands seed the per-service control
// commands, overlaid by the root-owned system config (see internal/config —
// these run as root, so they are never read from the user's home). Only
// names with both get a "Restart service" button; restart is opt-in per
// known service because a generic kill-and-relaunch of a GUI app from root
// loses its state and can't reattach to the user's desktop session.
// Stop and start are separate (not one "stop && start" string) so cold
// restart can truncate the buffer-pool dump file between them — the only
// point in a clean restart where truncation actually sticks.
var defaultStopCommands = map[string]string{
	"mysqld":   "/opt/lampp/lampp stopmysql",
	"mariadbd": "/opt/lampp/lampp stopmysql",
}

var defaultStartCommands = map[string]string{
	"mysqld":   "/opt/lampp/lampp startmysql",
	"mariadbd": "/opt/lampp/lampp startmysql",
}

// defaultBufferPoolPaths seeds the name -> buffer-pool-dump-file map,
// overlaid by the system config. Names present here (that also have
// stop/start commands) get a "Cold restart" button.
var defaultBufferPoolPaths = map[string]string{
	"mysqld":   "/opt/lampp/var/mysql/ib_buffer_pool",
	"mariadbd": "/opt/lampp/var/mysql/ib_buffer_pool",
}

// App is bound to the Wails frontend: every exported method is callable
// from JS, and ctx (once startup runs) lets it emit events back to it.
type App struct {
	ctx         context.Context
	tracker     *tracker.Tracker
	limit       uint64
	systemTotal uint64

	// visible mirrors whether the window is currently shown. While hidden
	// (the normal tray-resident state), per-tick UI events are skipped so
	// the webview isn't rendering charts nobody can see; alerts still go
	// through (and show the window).
	visible atomic.Bool

	namesMu      sync.Mutex
	watchedNames map[string]bool // lowercased exact process names

	// Command/path maps are built once in Startup (defaults overlaid by the
	// root-owned system config) and read-only afterwards, so they need no
	// locking. All keys are lowercased process names.
	stopCommands    map[string]string
	startCommands   map[string]string
	restartCommands map[string]string // legacy single-string "stop && start" form
	bufferPoolPaths map[string]string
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

// SetVisible records whether the window is currently shown. Called from
// main's OnBeforeClose hook (hide) and the tray's Show handler.
func (a *App) SetVisible(v bool) {
	a.visible.Store(v)
}

// Startup is a Wails lifecycle hook: it loads the persisted watched-name
// list (seeding it on first run), immediately tracks any already-running
// processes that match (so monitoring is on before the user ever opens the
// window), and starts the poll ticker. Runs once, before the frontend is
// shown.
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx

	// A previous run that crashed (or was SIGKILLed) never got to uncap its
	// groups; sweep any leftover stasis cgroups so processes aren't still
	// silently squeezed by a cap this run doesn't know about.
	_ = cgroup.CleanupAll()

	cfg, _ := config.Load()

	names := defaultWatchedNames
	if len(cfg.WatchedNames) > 0 {
		names = cfg.WatchedNames
	}
	a.namesMu.Lock()
	self := strings.ToLower(procutil.SelfName())
	for _, n := range names {
		// Older configs may list stasis itself, which it refuses to track.
		if n = strings.ToLower(n); n != self {
			a.watchedNames[n] = true
		}
	}
	a.namesMu.Unlock()

	// Privileged command/path maps: compiled-in defaults overlaid by the
	// root-owned system config (system config wins on a key collision).
	// Built once here, read-only afterwards.
	a.stopCommands = mergeLower(defaultStopCommands, cfg.StopCommands)
	a.startCommands = mergeLower(defaultStartCommands, cfg.StartCommands)
	a.restartCommands = mergeLower(nil, cfg.RestartCommands)
	a.bufferPoolPaths = mergeLower(defaultBufferPoolPaths, cfg.BufferPoolPaths)

	a.autoTrackWatched()
	go a.pollLoop()
}

// mergeLower copies defaults then overlay into a new map, lowercasing keys.
func mergeLower(defaults, overlay map[string]string) map[string]string {
	out := make(map[string]string, len(defaults)+len(overlay))
	for k, v := range defaults {
		out[strings.ToLower(k)] = v
	}
	for k, v := range overlay {
		out[strings.ToLower(k)] = v
	}
	return out
}

// autoTrackWatched scans running processes and starts tracking any whose
// name (case-insensitive, exact) is in the watched set and aren't already
// tracked. Called on startup and periodically from pollLoop so monitoring
// stays on even if a watched process (e.g. mysqld) restarts under a new
// PID later. Uses the cheap name-only scan (procutil.FindByNames) rather
// than a full ListProcesses, since this runs every few seconds.
func (a *App) autoTrackWatched() {
	a.namesMu.Lock()
	names := make(map[string]bool, len(a.watchedNames))
	for n := range a.watchedNames {
		names[n] = true
	}
	a.namesMu.Unlock()
	if len(names) == 0 {
		return
	}
	for _, info := range procutil.FindByNames(names) {
		a.tracker.Add(info)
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
	return config.SaveWatchedNames(list)
}

// Shutdown is a Wails lifecycle hook: it resumes every paused process and
// removes every group cap, so quitting stasis never leaves a process
// frozen or a kernel memory ceiling silently enforced with nobody
// managing it.
func (a *App) Shutdown(ctx context.Context) {
	a.tracker.ResumeAllPaused()
	a.tracker.UncapAll()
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
		alerts, sysUsed := a.tracker.Refresh()
		list := a.tracker.List()
		tray.PushTracked(toTraySummaries(list))

		// An alert means a process just got frozen and is waiting on a
		// human decision — surface the window even if it was hidden in
		// the tray, or the alert would sit unseen indefinitely. Done even
		// when a.visible is set: that only means "not hidden to the tray",
		// so the window may still be minimised or behind others.
		if len(alerts) > 0 {
			tray.PresentWindow(a.ctx)
			a.visible.Store(true)
		}
		// Per-tick chart/table updates only matter while the window is
		// visible; while hidden in the tray, skipping them keeps the
		// webview from re-rendering charts nobody can see. Alerts are
		// emitted unconditionally (the window was just shown above).
		if a.visible.Load() {
			runtime.EventsEmit(a.ctx, "tracker:update", list)
			if sysUsed > 0 {
				runtime.EventsEmit(a.ctx, "system:update", sysUsed)
			}
		}
		for _, alert := range alerts {
			runtime.EventsEmit(a.ctx, "tracker:alert", alert)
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

// ListProcesses returns every running process except stasis's own (which
// can't be tracked), heaviest-RSS first.
func (a *App) ListProcesses() ([]procutil.Info, error) {
	infos, err := procutil.ListProcesses()
	return slices.DeleteFunc(infos, func(i procutil.Info) bool {
		return procutil.IsSelf(i.PID)
	}), err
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

// GetRestartCommands returns a lowercased name -> display-command map for
// every name that can be restarted (a stop+start pair, or a legacy
// compound command), so the frontend can show a "Restart service" button
// only for those.
func (a *App) GetRestartCommands() map[string]string {
	out := make(map[string]string, len(a.restartCommands)+len(a.stopCommands))
	maps.Copy(out, a.restartCommands)
	for k, stop := range a.stopCommands {
		if start, ok := a.startCommands[k]; ok {
			out[k] = stop + " && " + start
		}
	}
	return out
}

func runShell(what, cmdStr string) error {
	out, err := exec.Command("sh", "-c", cmdStr).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s failed: %w: %s", what, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RestartService cleanly stops and starts the named service (matched case-
// insensitively) — e.g. mysqld via its XAMPP wrapper. Prefers the
// stop+start command pair; falls back to a legacy compound restart command.
// Blocks until done.
func (a *App) RestartService(name string) error {
	lower := strings.ToLower(name)
	stop, hasStop := a.stopCommands[lower]
	start, hasStart := a.startCommands[lower]
	if hasStop && hasStart {
		if err := runShell("stop "+name, stop); err != nil {
			return err
		}
		return runShell("start "+name, start)
	}
	if cmdStr, ok := a.restartCommands[lower]; ok {
		return runShell("restart "+name, cmdStr)
	}
	return fmt.Errorf("no restart command configured for %q", name)
}

// GetBufferPoolPaths returns the lowercased name -> buffer-pool-dump-file
// map, limited to names that can actually be cold-restarted (a stop+start
// pair is also configured), so the frontend shows the "Cold restart"
// button only where it will work.
func (a *App) GetBufferPoolPaths() map[string]string {
	out := make(map[string]string)
	for k, v := range a.bufferPoolPaths {
		if _, ok := a.stopCommands[k]; !ok {
			continue
		}
		if _, ok := a.startCommands[k]; !ok {
			continue
		}
		out[k] = v
	}
	return out
}

// ColdRestart restarts the named service with its buffer-pool dump file
// truncated *between* stop and start, so it comes back up cold instead of
// re-warming to its old memory footprint. The ordering is the whole point:
// MySQL/MariaDB re-dump the buffer pool during clean shutdown
// (innodb_buffer_pool_dump_at_shutdown is ON by default), so truncating
// the file while the service is running gets silently overwritten — the
// truncation only sticks if it happens after the stop completes.
func (a *App) ColdRestart(name string) error {
	lower := strings.ToLower(name)
	path, ok := a.bufferPoolPaths[lower]
	if !ok {
		return fmt.Errorf("no buffer pool path configured for %q", name)
	}
	stop, hasStop := a.stopCommands[lower]
	start, hasStart := a.startCommands[lower]
	if !hasStop || !hasStart {
		return fmt.Errorf("cold restart needs separate stop/start commands for %q (a compound restart command can't have the truncation inserted mid-way)", name)
	}
	if err := runShell("stop "+name, stop); err != nil {
		return err
	}
	// Service is down: the shutdown dump has been written, nothing will
	// rewrite the file before startup reads it. A missing file is already
	// "cold" — not an error.
	if err := os.Truncate(path, 0); err != nil && !os.IsNotExist(err) {
		// Still bring the service back up before reporting.
		startErr := runShell("start "+name, start)
		if startErr != nil {
			return fmt.Errorf("clear buffer pool for %q: %v; and %v", name, err, startErr)
		}
		return fmt.Errorf("clear buffer pool for %q (service restarted warm): %w", name, err)
	}
	return runShell("start "+name, start)
}

// ReclaimGroup asks the kernel to reclaim idle memory from a tracked group
// (cold pages to swap, clean file pages dropped), returning RAM without
// killing or pausing anything. Works on any tracked group; skips one in
// import mode.
func (a *App) ReclaimGroup(name string) error {
	return a.tracker.ReclaimGroup(name)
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

// Package app is the Wails-bound backend layer. It replaces the Bubble Tea
// state machine: instead of a tea.Program pulling tick messages, App owns a
// ticker goroutine that pushes tracker state to the frontend via Wails
// events, and exposes plain methods the React frontend calls directly.
package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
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

	bytesPerGiB = 1024 * 1024 * 1024

	defaultLimitGB   = 2.0
	defaultReserveGB = 2.0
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
	systemTotal uint64
	journal     journal

	limitsMu  sync.Mutex
	limitGB   float64
	reserveGB float64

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

// New creates an App. limitGB and reserveGB are the thresholds given on the
// command line, or nil if they weren't: the values saved from the UI apply
// then, or the defaults. The system-wide ceiling is (total physical RAM -
// reserve): watched processes that are still growing get paused once total
// usage climbs past it, before the kernel's OOM killer has to step in. If
// the system memory total can't be read, the system-wide check is simply
// disabled (per-process limits still work).
func New(limitGB, reserveGB *float64) *App {
	a := &App{watchedNames: make(map[string]bool), limitGB: defaultLimitGB, reserveGB: defaultReserveGB}
	if stat, err := procutil.SystemMemory(); err == nil {
		a.systemTotal = stat.Total
	}
	if cfg, err := config.Load(); err == nil && a.checkLimits(cfg.LimitGB, cfg.ReserveGB) == nil {
		a.limitGB, a.reserveGB = cfg.LimitGB, cfg.ReserveGB
	}
	if limitGB != nil {
		a.limitGB = *limitGB
	}
	if reserveGB != nil {
		a.reserveGB = *reserveGB
	}
	limit, system := a.limitBytes()
	a.tracker = tracker.New(limit)
	a.tracker.SetLimits(limit, system)
	return a
}

// limitBytes converts the current limits to the tracker's per-process limit
// and system-wide ceiling (0 = disabled), in bytes.
func (a *App) limitBytes() (limit, system uint64) {
	limit = uint64(a.limitGB * bytesPerGiB)
	if reserve := uint64(a.reserveGB * bytesPerGiB); reserve < a.systemTotal {
		system = a.systemTotal - reserve
	}
	return limit, system
}

// checkLimits rejects thresholds that would pause everything or nothing.
func (a *App) checkLimits(limitGB, reserveGB float64) error {
	// Written so that NaN fails too.
	if !(limitGB >= 0.25 && limitGB <= 1024) {
		return fmt.Errorf("the limit for one process must be at least 0.25 GiB")
	}
	if !(reserveGB >= 0.25) || (a.systemTotal > 0 && reserveGB*bytesPerGiB >= float64(a.systemTotal)) {
		return fmt.Errorf("the memory to keep free must be at least 0.25 GiB and less than all of it")
	}
	return nil
}

// Limits is the current thresholds, for display.
type Limits struct {
	LimitGB     float64
	ReserveGB   float64
	SystemLimit uint64 // bytes; 0 = the system-wide check is disabled
	SystemTotal uint64 // bytes
}

// GetLimits returns the current thresholds.
func (a *App) GetLimits() Limits {
	a.limitsMu.Lock()
	defer a.limitsMu.Unlock()
	_, system := a.limitBytes()
	return Limits{LimitGB: a.limitGB, ReserveGB: a.reserveGB, SystemLimit: system, SystemTotal: a.systemTotal}
}

// SetLimits applies new thresholds immediately and saves them for later
// runs. Command-line flags, when given, still win at the next start.
func (a *App) SetLimits(limitGB, reserveGB float64) error {
	if err := a.checkLimits(limitGB, reserveGB); err != nil {
		return err
	}
	a.limitsMu.Lock()
	defer a.limitsMu.Unlock()
	a.limitGB, a.reserveGB = limitGB, reserveGB
	a.tracker.SetLimits(a.limitBytes())
	a.journal.add(false, "Set the limits: %g GiB for one process, %g GiB kept free.", limitGB, reserveGB)
	return config.SaveLimits(limitGB, reserveGB)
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
		tray.PushTracked(toTraySummaries(a.tracker.List()))
		if sysUsed > 0 {
			a.journal.sample(sysUsed)
		}
		a.journal.addAlerts(alerts)

		// An alert means a process just got frozen and is waiting on a
		// human decision — surface the window even if it was hidden in
		// the tray, or it would sit unseen indefinitely. Done even when
		// a.visible is set: that only means "not hidden to the tray", so
		// the window may still be minimised or behind others.
		if len(alerts) > 0 {
			tray.PresentWindow(a.ctx)
			a.visible.Store(true)
		}
		// Updates only matter while the window is visible; skipping them
		// while hidden keeps the webview from rendering for nobody.
		if a.visible.Load() {
			runtime.EventsEmit(a.ctx, "update", a.GetSnapshot())
		}
	}
}

// Snapshot is everything the frontend shows that changes over time, sent
// as one event so each poll causes one render.
type Snapshot struct {
	Tracked []tracker.Tracked
	History []uint64 // system memory in use, oldest first, one per poll
	Events  []Event  // newest first
}

// GetSnapshot returns the current Snapshot, for the first render.
func (a *App) GetSnapshot() Snapshot {
	events, history := a.journal.snapshot()
	return Snapshot{Tracked: a.tracker.List(), History: history, Events: events}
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

// Continue resumes one paused process.
func (a *App) Continue(pid int32) {
	name := a.nameOf(pid)
	a.tracker.Continue(pid)
	a.journal.add(false, "Resumed %s (PID %d).", name, pid)
}

// Kill terminates one process and stops tracking it.
func (a *App) Kill(pid int32) {
	name := a.nameOf(pid)
	a.tracker.Kill(pid)
	a.journal.add(false, "Killed %s (PID %d).", name, pid)
}

// ResumeGroup resumes every paused process named name.
func (a *App) ResumeGroup(name string) {
	for _, t := range a.group(name) {
		if t.Paused {
			a.tracker.Continue(t.Info.PID)
		}
	}
	a.journal.add(false, "Resumed %s.", name)
}

// SnoozeGroup resumes every process named name and suppresses pausing it
// for a fixed window.
func (a *App) SnoozeGroup(name string) {
	for _, t := range a.group(name) {
		a.tracker.IgnoreFor(t.Info.PID, ignoreForTime)
	}
	a.journal.add(false, "Snoozed %s for %d minutes.", name, int(ignoreForTime.Minutes()))
}

// KillGroup terminates every tracked process named name.
func (a *App) KillGroup(name string) {
	members := a.group(name)
	for _, t := range members {
		a.tracker.Kill(t.Info.PID)
	}
	if len(members) == 1 {
		a.journal.add(false, "Killed %s.", name)
	} else {
		a.journal.add(false, "Killed %s (%d processes).", name, len(members))
	}
}

// group returns the tracked processes named name (case-insensitively).
func (a *App) group(name string) []tracker.Tracked {
	return slices.DeleteFunc(a.tracker.List(), func(t tracker.Tracked) bool {
		return !strings.EqualFold(t.Info.Name, name)
	})
}

func (a *App) nameOf(pid int32) string {
	for _, t := range a.tracker.List() {
		if t.Info.PID == pid {
			return t.Info.Name
		}
	}
	return "a process"
}

// groupRSS reads the group's current combined RSS, in bytes.
func (a *App) groupRSS(name string) uint64 {
	var sum uint64
	for _, t := range a.group(name) {
		if rss, err := procutil.GetMemory(t.Info.PID); err == nil {
			sum += rss
		}
	}
	return sum
}

// CapMemoryGroupGB caps every currently-tracked process named name at a
// combined ceiling of capGB gigabytes via a shared cgroup (see
// internal/cgroup), and lets them keep running instead of freezing them
// with SIGSTOP — for processes doing legitimate heavy work (like a large
// DB import, or a pile of editor windows) that shouldn't be paused
// outright, just bounded as a group.
func (a *App) CapMemoryGroupGB(name string, capGB float64) error {
	bytes, err := capBytes(capGB)
	if err != nil {
		return err
	}
	if err := a.tracker.CapGroup(name, bytes); err != nil {
		return err
	}
	a.journal.add(false, "Capped %s at %g GiB.", name, capGB)
	return nil
}

func capBytes(gb float64) (uint64, error) {
	if !(gb >= 0.25 && gb <= 1024) { // also rejects NaN
		return 0, fmt.Errorf("a memory cap must be at least 0.25 GiB")
	}
	return uint64(gb * bytesPerGiB), nil
}

// UncapMemoryGroup removes a group's cgroup memory cap, returning its
// processes to plain threshold-based tracking.
func (a *App) UncapMemoryGroup(name string) error {
	err := a.tracker.UncapGroup(name)
	if err == nil {
		a.journal.add(false, "Removed the cap on %s.", name)
	}
	return err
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
	err := a.restartService(name)
	a.logRestart(name, "Restarted %s.", err)
	return err
}

func (a *App) logRestart(name, done string, err error) {
	if err != nil {
		a.journal.add(false, "Restarting %s failed.", name)
		return
	}
	a.journal.add(false, done, name)
}

func (a *App) restartService(name string) error {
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
	err := a.coldRestart(name)
	a.logRestart(name, "Restarted %s with an empty buffer pool.", err)
	return err
}

func (a *App) coldRestart(name string) error {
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
//
// The kernel reports EAGAIN whenever it frees less than asked, which is the
// normal case, not a failure.
func (a *App) ReclaimGroup(name string) error {
	before := a.groupRSS(name)
	err := a.tracker.ReclaimGroup(name)
	after := a.groupRSS(name)
	if before > after && before-after >= bytesPerGiB/20 {
		a.journal.add(false, "Reclaimed %s from %s.", gib(before-after), name)
		return nil
	}
	if err == nil || errors.Is(err, syscall.EAGAIN) {
		a.journal.add(false, "%s had no idle memory to reclaim.", name)
		return nil
	}
	return err
}

// EnterImportMode protects name (full RAM, never paused/capped/killed) and
// caps every other tracked group at othersCapGB each, so the kernel reclaims
// their memory for a heavy job like a large DB import.
func (a *App) EnterImportMode(name string, othersCapGB float64) error {
	bytes, err := capBytes(othersCapGB)
	if err != nil {
		return err
	}
	if err := a.tracker.EnterImportMode(name, bytes); err != nil {
		return err
	}
	a.journal.add(false, "Started import mode for %s; other apps capped at %g GiB.", name, othersCapGB)
	return nil
}

// ExitImportMode ends import mode: restores the other groups and caps name at
// normalCapGB, its normal off-import ceiling.
func (a *App) ExitImportMode(name string, normalCapGB float64) error {
	bytes, err := capBytes(normalCapGB)
	if err != nil {
		return err
	}
	if err := a.tracker.ExitImportMode(name, bytes); err != nil {
		return err
	}
	a.journal.add(false, "Ended import mode; %s capped at %g GiB.", name, normalCapGB)
	return nil
}

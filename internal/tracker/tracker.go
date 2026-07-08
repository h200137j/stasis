// Package tracker owns the set of monitored PIDs and the threshold logic.
// It is deliberately independent of Bubble Tea: the TUI polls it from a
// tea.Cmd, and main's OS-signal handler calls it directly during shutdown,
// so it must be safe to call from more than one goroutine.
package tracker

import (
	"sort"
	"strings"
	"sync"
	"time"

	"stasis/internal/cgroup"
	"stasis/internal/procutil"
)

// Tracked is one monitored process plus the state the tracker layers on
// top of it (paused, temporarily ignored, or capped).
type Tracked struct {
	Info        procutil.Info
	Paused      bool
	IgnoreUntil time.Time
	// Capped and CapBytes describe a cgroup memory cap (see
	// internal/cgroup): the process keeps running under kernel-enforced
	// memory pressure instead of being frozen with SIGSTOP. Mutually
	// exclusive in practice with Paused — Cap() clears Paused so a capped
	// process actually runs.
	Capped   bool
	CapBytes uint64
}

// Reason identifies why an Alert was raised.
type Reason string

const (
	// ReasonProcessLimit: this process, by itself, exceeded Tracker.Limit.
	ReasonProcessLimit Reason = "process-limit"
	// ReasonSystemLimit: total system memory usage exceeded
	// Tracker.SystemLimit, and this process was paused to stop it from
	// growing further and pushing the machine into the OOM killer.
	ReasonSystemLimit Reason = "system-limit"
)

// Alert is emitted the instant a tracked process is paused, either because
// it individually crossed Limit or because it was chosen to relieve
// system-wide memory pressure. By the time an Alert exists, the process
// has already been paused — Refresh pauses inline, before returning, so
// the UI never gets a window where a runaway process is still running
// unpaused.
type Alert struct {
	PID    int32
	Name   string
	Usage  uint64
	Limit  uint64
	Reason Reason
}

// Tracker is safe for concurrent use: the Bubble Tea poll Cmd calls
// Refresh from a background goroutine while the main goroutine's signal
// handler may call ResumeAllPaused concurrently during shutdown.
type Tracker struct {
	mu sync.Mutex
	// Limit is the per-process memory threshold, in bytes: any single
	// tracked process using more than this is paused on its own.
	Limit uint64
	// SystemLimit is the total-system-memory ceiling, in bytes. Zero
	// disables the check. Unlike Limit, pausing a process doesn't free its
	// already-resident memory — SIGSTOP only stops it from growing further
	// — so this exists to arrest growth before the kernel's OOM killer has
	// to step in, not to reclaim memory that's already committed.
	SystemLimit uint64
	items       map[int32]*Tracked
}

// New creates a Tracker with the given per-process memory threshold, in
// bytes. SystemLimit defaults to 0 (disabled); set it directly to enable
// the system-wide check.
func New(limitBytes uint64) *Tracker {
	return &Tracker{Limit: limitBytes, items: make(map[int32]*Tracked)}
}

// Add begins tracking a process. A no-op if it's already tracked.
func (t *Tracker) Add(info procutil.Info) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.items[info.PID]; !ok {
		t.items[info.PID] = &Tracked{Info: info}
	}
}

// RemoveByName stops tracking every process with an exact (case-
// insensitive) name match, resuming it if paused and removing any cgroup
// cap first — used when the user unchecks a watched name, so nothing is
// left frozen or capped behind after it's no longer being watched.
func (t *Tracker) RemoveByName(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lower := strings.ToLower(name)
	for pid, tr := range t.items {
		if strings.ToLower(tr.Info.Name) != lower {
			continue
		}
		if tr.Capped {
			_ = cgroup.Uncap(pid)
		}
		if tr.Paused {
			_ = procutil.Resume(pid)
		}
		delete(t.items, pid)
	}
}

// List returns a point-in-time snapshot of all tracked processes, sorted
// by PID so the dashboard renders in a stable order across refreshes.
func (t *Tracker) List() []Tracked {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Tracked, 0, len(t.items))
	for _, v := range t.items {
		out = append(out, *v)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Info.PID < out[j-1].Info.PID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Refresh re-reads RSS for every tracked process, then applies two
// independent checks. Any process that has exited is dropped first.
//
//  1. Per-process: any running (not paused, not under a temporary ignore)
//     process that now exceeds Limit is paused with SIGSTOP, and an Alert
//     with ReasonProcessLimit is returned for it.
//  2. System-wide: if SystemLimit is set and total system memory usage
//     exceeds it, the largest remaining unpaused tracked processes are
//     paused (largest RSS first) until usage is estimated back under the
//     limit or there's nothing left to pause, each generating an Alert
//     with ReasonSystemLimit.
//
// Pausing happens synchronously inside this call, not after the UI
// reacts, so a process is frozen the instant either condition is crossed.
func (t *Tracker) Refresh() []Alert {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	var alerts []Alert
	for pid, tr := range t.items {
		rss, err := procutil.GetMemory(pid)
		if err != nil {
			delete(t.items, pid) // process exited
			if tr.Capped {
				_ = cgroup.Uncap(pid) // clean up its now-orphaned cgroup dir
			}
			continue
		}
		tr.Info.RSS = rss

		if tr.Capped || tr.Paused || now.Before(tr.IgnoreUntil) {
			continue // kernel is already enforcing a capped process's ceiling
		}
		if rss > t.Limit {
			_ = procutil.Pause(pid)
			tr.Paused = true
			alerts = append(alerts, Alert{PID: pid, Name: tr.Info.Name, Usage: rss, Limit: t.Limit, Reason: ReasonProcessLimit})
		}
	}

	alerts = append(alerts, t.enforceSystemLimit(now)...)
	return alerts
}

// enforceSystemLimit pauses tracked processes, largest RSS first, until
// system memory usage is estimated back under SystemLimit. Must be called
// with t.mu already held.
func (t *Tracker) enforceSystemLimit(now time.Time) []Alert {
	if t.SystemLimit == 0 {
		return nil
	}
	stat, err := procutil.SystemMemory()
	if err != nil || stat.Used <= t.SystemLimit {
		return nil
	}
	needToFree := stat.Used - t.SystemLimit

	candidates := make([]*Tracked, 0, len(t.items))
	for _, tr := range t.items {
		if !tr.Capped && !tr.Paused && !now.Before(tr.IgnoreUntil) {
			candidates = append(candidates, tr)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Info.RSS > candidates[j].Info.RSS })

	var alerts []Alert
	for _, tr := range candidates {
		if needToFree == 0 {
			break
		}
		_ = procutil.Pause(tr.Info.PID)
		tr.Paused = true
		alerts = append(alerts, Alert{PID: tr.Info.PID, Name: tr.Info.Name, Usage: tr.Info.RSS, Limit: t.SystemLimit, Reason: ReasonSystemLimit})
		if tr.Info.RSS >= needToFree {
			needToFree = 0
		} else {
			needToFree -= tr.Info.RSS
		}
	}
	return alerts
}

// Continue resumes a paused process (SIGCONT) and clears its paused flag.
func (t *Tracker) Continue(pid int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.items[pid]; ok {
		_ = procutil.Resume(pid)
		tr.Paused = false
	}
}

// Kill sends SIGKILL and stops tracking the process.
func (t *Tracker) Kill(pid int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.items[pid]; ok && tr.Capped {
		_ = cgroup.Uncap(pid) // clean up its cgroup dir; the process is about to die anyway
	}
	_ = procutil.Terminate(pid)
	delete(t.items, pid)
}

// Cap moves pid into its own cgroup with a hard memory ceiling at
// capBytes (soft-throttled a bit before that via memory.high), so it
// keeps running instead of being frozen — the kernel reclaims and
// throttles its memory as it nears the cap, and only kills that one
// process, contained to its own cgroup, if it truly can't stay under it.
// Resumes the process first if it was paused, since the point is to let
// it continue.
func (t *Tracker) Cap(pid int32, capBytes uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr, ok := t.items[pid]
	if !ok {
		return nil
	}
	if err := cgroup.Cap(pid, capBytes); err != nil {
		return err
	}
	if tr.Paused {
		_ = procutil.Resume(pid)
		tr.Paused = false
	}
	tr.Capped = true
	tr.CapBytes = capBytes
	return nil
}

// Uncap removes a process's cgroup memory cap, returning it to plain
// threshold-based tracking.
func (t *Tracker) Uncap(pid int32) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr, ok := t.items[pid]
	if !ok {
		return nil
	}
	if err := cgroup.Uncap(pid); err != nil {
		return err
	}
	tr.Capped = false
	tr.CapBytes = 0
	return nil
}

// IgnoreFor resumes a paused process and suppresses further threshold
// alerts for it until d has elapsed.
func (t *Tracker) IgnoreFor(pid int32, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.items[pid]; ok {
		_ = procutil.Resume(pid)
		tr.Paused = false
		tr.IgnoreUntil = time.Now().Add(d)
	}
}

// ResumeAllPaused sends SIGCONT to every currently paused process. Called
// on shutdown (Ctrl+C in the TUI, or SIGINT/SIGTERM to the whole program)
// so the monitor never leaves an app permanently frozen in the background.
// Idempotent: safe to call more than once during the same shutdown.
func (t *Tracker) ResumeAllPaused() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, tr := range t.items {
		if tr.Paused {
			_ = procutil.Resume(tr.Info.PID)
			tr.Paused = false
		}
	}
}

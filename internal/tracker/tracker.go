// Package tracker owns the set of monitored PIDs and the threshold logic.
// It is deliberately independent of Bubble Tea: the TUI polls it from a
// tea.Cmd, and main's OS-signal handler calls it directly during shutdown,
// so it must be safe to call from more than one goroutine.
package tracker

import (
	"fmt"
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
	// Protected marks a group under import mode: never auto-paused, capped,
	// or killed, and kept uncapped so it can use full RAM (e.g. mysqld
	// running a large import). Set by EnterImportMode, cleared by
	// ExitImportMode. See tracker.EnterImportMode.
	Protected bool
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
	// groupCaps records which process names (lowercased) have a group-wide
	// cgroup cap active, and at what combined ceiling — so Add can join a
	// newly-appeared instance (e.g. a restarted process, or a rescan
	// picking up one that just launched) into the existing cap.
	groupCaps map[string]uint64
	// importProtected is the lowercased name of the group under import mode
	// (see EnterImportMode), or "" when import mode is off. importCappedNames
	// maps lowercased -> original name for every OTHER group import mode
	// capped, so ExitImportMode uncaps exactly those and leaves a group the
	// user manually capped alone.
	importProtected   string
	importCappedNames map[string]string
}

// New creates a Tracker with the given per-process memory threshold, in
// bytes. SystemLimit defaults to 0 (disabled); set it directly to enable
// the system-wide check.
func New(limitBytes uint64) *Tracker {
	return &Tracker{Limit: limitBytes, items: make(map[int32]*Tracked), groupCaps: make(map[string]uint64)}
}

// Add begins tracking a process. A no-op if it's already tracked. If its
// name already has a group memory cap active, it's immediately joined
// into that shared cgroup too.
func (t *Tracker) Add(info procutil.Info) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.items[info.PID]; ok {
		return
	}
	tr := &Tracked{Info: info}
	lower := strings.ToLower(info.Name)
	if t.importProtected != "" && lower == t.importProtected {
		// Import mode is on for this name (e.g. mysqld restarted under a new
		// PID mid-import): keep it protected and uncapped, never joined to a cap.
		tr.Protected = true
	} else if capBytes, ok := t.groupCaps[lower]; ok {
		if err := cgroup.JoinGroup(info.Name, info.PID); err == nil {
			tr.Capped = true
			tr.CapBytes = capBytes
		}
	}
	t.items[info.PID] = tr
}

// RemoveByName stops tracking every process with an exact (case-
// insensitive) name match, resuming it if paused and removing any group
// memory cap first — used when the user unchecks a watched name, so
// nothing is left frozen or capped behind after it's no longer watched.
func (t *Tracker) RemoveByName(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lower := strings.ToLower(name)
	var cappedPIDs []int32
	for pid, tr := range t.items {
		if strings.ToLower(tr.Info.Name) != lower {
			continue
		}
		if tr.Capped {
			cappedPIDs = append(cappedPIDs, pid)
		}
		if tr.Paused {
			_ = procutil.Resume(pid)
		}
		delete(t.items, pid)
	}
	if _, ok := t.groupCaps[lower]; ok {
		delete(t.groupCaps, lower)
		_ = cgroup.UncapGroup(name, cappedPIDs)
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
			// Process exited: the kernel already drops dead tasks from
			// cgroup.procs on its own, and the shared group dir (if any)
			// stays put for its still-alive siblings, so nothing else to
			// clean up here.
			delete(t.items, pid)
			continue
		}
		tr.Info.RSS = rss

		if tr.Protected || tr.Capped || tr.Paused || now.Before(tr.IgnoreUntil) {
			continue // protected (import mode) or kernel is already enforcing a capped process's ceiling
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
		if !tr.Protected && !tr.Capped && !tr.Paused && !now.Before(tr.IgnoreUntil) {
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

// Kill sends SIGKILL and stops tracking the process. If it was the last
// member of a capped group, the group's cgroup is left in place (cheap,
// and ready for the group to be re-populated) — only UncapGroup removes it.
func (t *Tracker) Kill(pid int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = procutil.Terminate(pid)
	delete(t.items, pid)
}

// CapGroup caps every currently-tracked process named name at a combined
// ceiling of capBytes, via one shared cgroup (see internal/cgroup) — the
// point is to bound what a whole group of processes (all 27 "code"
// windows, say) can use in total, not any single instance. They keep
// running instead of being frozen; the kernel reclaims and throttles as
// their combined usage nears the cap. Any newly-appeared instance of name
// is joined automatically by Add. Resumes any paused members first, since
// the point is to let them continue.
func (t *Tracker) CapGroup(name string, capBytes uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := cgroup.CapGroup(name, capBytes); err != nil {
		return err
	}
	lower := strings.ToLower(name)
	t.groupCaps[lower] = capBytes
	for pid, tr := range t.items {
		if strings.ToLower(tr.Info.Name) != lower {
			continue
		}
		if err := cgroup.JoinGroup(name, pid); err != nil {
			continue // best-effort: leave it out of the group rather than fail the whole call
		}
		if tr.Paused {
			_ = procutil.Resume(pid)
			tr.Paused = false
		}
		tr.Capped = true
		tr.CapBytes = capBytes
	}
	return nil
}

// UncapGroup removes name's group memory cap, returning its processes to
// plain threshold-based tracking.
func (t *Tracker) UncapGroup(name string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	lower := strings.ToLower(name)
	delete(t.groupCaps, lower)
	var pids []int32
	for pid, tr := range t.items {
		if strings.ToLower(tr.Info.Name) == lower {
			pids = append(pids, pid)
			tr.Capped = false
			tr.CapBytes = 0
		}
	}
	return cgroup.UncapGroup(name, pids)
}

// ReclaimGroup asks the kernel to reclaim memory from the named group — cold
// anon pages to swap, clean file-backed pages dropped — returning RAM for a
// group that is largely idle. It targets roughly half the group's current
// resident memory (a conservative amount that reclaims cold pages without
// forcing the whole working set out only to fault straight back). A group's
// hot pages can't be reclaimed, so the actual amount freed depends on how idle
// it is, and needs swap headroom for anon pages. Refuses a protected (import
// mode) group: reclaiming a DB buffer pool just thrashes it. Best-effort — a
// returned error usually means "reclaimed less than asked", not "nothing".
func (t *Tracker) ReclaimGroup(name string) error {
	t.mu.Lock()
	lower := strings.ToLower(name)
	_, capped := t.groupCaps[lower]
	var pids []int32
	var totalRSS uint64
	protected := false
	for _, tr := range t.items {
		if strings.ToLower(tr.Info.Name) != lower {
			continue
		}
		if tr.Protected {
			protected = true
		}
		pids = append(pids, tr.Info.PID)
		totalRSS += tr.Info.RSS
	}
	t.mu.Unlock() // reclaim can block on the kernel; don't hold up Refresh

	if protected {
		return fmt.Errorf("group %q is in import mode (protected); reclaim would thrash it", name)
	}
	if len(pids) == 0 || totalRSS == 0 {
		return nil
	}
	target := totalRSS / 2
	if capped {
		// pids already live in the cap's cgroup — reclaim in place so we
		// don't disturb the cap.
		return cgroup.Reclaim(name, target)
	}
	return cgroup.ReclaimTransient(name, pids, target)
}

// EnterImportMode protects the named group so it can use full RAM (untouched
// by auto-pause/cap/kill), and caps every OTHER tracked group at
// othersCapBytes each so the kernel reclaims their pages and hands the memory
// to the protected group — the setup for a heavy job like a large DB import.
// Protecting the group also removes any existing cap on it (otherwise the
// import would hit the old ceiling and get OOM-killed). Groups the user
// manually capped before import mode are left untouched, so they aren't
// wrongly freed on exit. Best-effort per group; records state so exit can
// undo exactly what it did and newly-appeared instances behave (see Add).
func (t *Tracker) EnterImportMode(name string, othersCapBytes uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	lower := strings.ToLower(name)

	// 1. Protect the named group: resume it if paused (protected means it
	//    must actually run) and drop any existing cap so it gets full RAM.
	var protectedPIDs []int32
	for pid, tr := range t.items {
		if strings.ToLower(tr.Info.Name) != lower {
			continue
		}
		tr.Protected = true
		if tr.Paused {
			_ = procutil.Resume(pid)
			tr.Paused = false
		}
		if tr.Capped {
			protectedPIDs = append(protectedPIDs, pid)
			tr.Capped = false
			tr.CapBytes = 0
		}
	}
	if _, ok := t.groupCaps[lower]; ok {
		delete(t.groupCaps, lower)
		_ = cgroup.UncapGroup(name, protectedPIDs)
	}

	// 2. Squeeze every OTHER group. Collect distinct names (lower -> original
	//    for correct cgroup paths), then cap each — skipping any the user
	//    already capped manually, which stays at its own ceiling.
	otherNames := make(map[string]string)
	for _, tr := range t.items {
		l := strings.ToLower(tr.Info.Name)
		if l != lower {
			otherNames[l] = tr.Info.Name
		}
	}
	capped := make(map[string]string)
	for l, orig := range otherNames {
		if _, already := t.groupCaps[l]; already {
			continue // respect a pre-existing manual cap; leave it alone
		}
		if err := cgroup.CapGroup(orig, othersCapBytes); err != nil {
			continue // best-effort: skip this group rather than fail the whole call
		}
		t.groupCaps[l] = othersCapBytes
		capped[l] = orig
		for pid, tr := range t.items {
			if strings.ToLower(tr.Info.Name) != l {
				continue
			}
			if err := cgroup.JoinGroup(orig, pid); err != nil {
				continue
			}
			if tr.Paused {
				_ = procutil.Resume(pid)
				tr.Paused = false
			}
			tr.Capped = true
			tr.CapBytes = othersCapBytes
		}
	}

	t.importProtected = lower
	t.importCappedNames = capped
	return nil
}

// ExitImportMode ends import mode: clears protection on name, uncaps exactly
// the groups EnterImportMode capped (leaving any pre-existing manual cap in
// place), and caps the previously-protected group at normalCapBytes so it
// returns to a normal ceiling like any other group.
func (t *Tracker) ExitImportMode(name string, normalCapBytes uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	lower := strings.ToLower(name)

	for _, tr := range t.items {
		if strings.ToLower(tr.Info.Name) == lower {
			tr.Protected = false
		}
	}

	// Uncap only what import mode capped.
	for l, orig := range t.importCappedNames {
		delete(t.groupCaps, l)
		var pids []int32
		for pid, tr := range t.items {
			if strings.ToLower(tr.Info.Name) == l {
				pids = append(pids, pid)
				tr.Capped = false
				tr.CapBytes = 0
			}
		}
		_ = cgroup.UncapGroup(orig, pids)
	}

	// Cap the previously-protected group at its normal off-import ceiling.
	if err := cgroup.CapGroup(name, normalCapBytes); err == nil {
		t.groupCaps[lower] = normalCapBytes
		for pid, tr := range t.items {
			if strings.ToLower(tr.Info.Name) != lower {
				continue
			}
			if err := cgroup.JoinGroup(name, pid); err != nil {
				continue
			}
			if tr.Paused {
				_ = procutil.Resume(pid)
				tr.Paused = false
			}
			tr.Capped = true
			tr.CapBytes = normalCapBytes
		}
	}

	t.importProtected = ""
	t.importCappedNames = nil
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

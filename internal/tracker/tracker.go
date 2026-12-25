// Package tracker owns the set of monitored PIDs and the threshold logic.
// It is deliberately independent of Bubble Tea: the TUI polls it from a
// tea.Cmd, and main's OS-signal handler calls it directly during shutdown,
// so it must be safe to call from more than one goroutine.
package tracker

import (
	"errors"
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
	// PauseReason is why stasis last paused this process. Only meaningful
	// while Paused.
	PauseReason Reason
	// prevRSS is the RSS observed on the previous Refresh, used to tell
	// which processes are actively growing when the system-wide limit is
	// crossed. Zero means "no baseline yet" (treated as growing, since an
	// unknown process is the riskier assumption under memory pressure).
	prevRSS uint64
	// grew records whether this process's RSS rose by at least
	// growthEpsilon between the last two Refreshes (or has no baseline).
	// Only valid within the Refresh that set it.
	grew bool
}

// growthEpsilon is the minimum per-tick RSS increase that counts as
// "actively growing" for the system-limit check, filtering out normal
// allocator jitter.
const growthEpsilon = 4 << 20 // 4 MiB

// resumeGrace is how long a manual resume suppresses re-pausing. Without
// it, resuming a process whose RSS is still over the limit gets it frozen
// again on the very next tick, looping an alert at the user every second.
const resumeGrace = 15 * time.Second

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
	// isSelf is procutil.IsSelf, replaceable because tests track their own
	// child processes.
	isSelf func(pid int32) bool
}

// ErrProtected is returned by ReclaimGroup for a group in import mode.
var ErrProtected = errors.New("in import mode, so its memory can't be reclaimed")

// New creates a Tracker with the given per-process memory threshold, in
// bytes. SystemLimit defaults to 0 (disabled); set it directly to enable
// the system-wide check.
func New(limitBytes uint64) *Tracker {
	return &Tracker{Limit: limitBytes, items: make(map[int32]*Tracked), groupCaps: make(map[string]uint64), isSelf: procutil.IsSelf}
}

// SetLimits changes both thresholds, in bytes, from the next Refresh on.
// A systemLimit of 0 disables the system-wide check.
func (t *Tracker) SetLimits(limit, systemLimit uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Limit = limit
	t.SystemLimit = systemLimit
}

// Add begins tracking a process. A no-op if it's already tracked. If its
// name already has a group memory cap active, it's immediately joined
// into that shared cgroup too. stasis's own processes are never tracked,
// whatever the watch list says (see procutil.IsSelf).
func (t *Tracker) Add(info procutil.Info) {
	if t.isSelf(info.PID) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.items[info.PID]; ok {
		return
	}
	tr := &Tracked{Info: info, prevRSS: info.RSS}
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
	// Unwatching the group that import mode is protecting ends import mode:
	// otherwise every other group stays squeezed with no protected row left
	// in the UI to end it from, and re-watching the name later would
	// silently re-protect it.
	if lower == t.importProtected {
		t.endImportLocked()
	}
}

// endImportLocked uncaps exactly the groups EnterImportMode capped and
// clears import state, without re-capping the protected group. Must be
// called with t.mu held.
func (t *Tracker) endImportLocked() {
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
	t.importProtected = ""
	t.importCappedNames = nil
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
	sort.Slice(out, func(i, j int) bool { return out[i].Info.PID < out[j].Info.PID })
	return out
}

// Refresh re-reads RSS for every tracked process, then applies two
// independent checks. Any process that has exited is dropped first.
//
//  1. Per-process: any running (not paused, not under a temporary ignore)
//     process that now exceeds Limit is paused with SIGSTOP, and an Alert
//     with ReasonProcessLimit is returned for it.
//  2. System-wide: if SystemLimit is set and total system memory usage
//     exceeds it, every eligible tracked process that is *actively
//     growing* is paused, each generating an Alert with
//     ReasonSystemLimit. Pausing frees no memory (SIGSTOP only stops
//     further growth), so already-static processes are left alone —
//     pausing them wouldn't bring usage down and would just cascade
//     until everything tracked was frozen.
//
// Pausing happens synchronously inside this call, not after the UI
// reacts, so a process is frozen the instant either condition is crossed.
//
// The second return value is current system-wide memory usage in bytes
// (0 if it couldn't be read), so callers don't have to re-read it.
func (t *Tracker) Refresh() ([]Alert, uint64) {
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
		tr.grew = tr.prevRSS == 0 || rss > tr.prevRSS+growthEpsilon
		tr.prevRSS = rss
		tr.Info.RSS = rss

		if tr.Protected || tr.Capped || tr.Paused || now.Before(tr.IgnoreUntil) {
			continue // protected (import mode) or kernel is already enforcing a capped process's ceiling
		}
		if rss > t.Limit {
			_ = procutil.Pause(pid)
			tr.Paused = true
			tr.PauseReason = ReasonProcessLimit
			alerts = append(alerts, Alert{PID: pid, Name: tr.Info.Name, Usage: rss, Limit: t.Limit, Reason: ReasonProcessLimit})
		}
	}

	var sysUsed uint64
	if stat, err := procutil.SystemMemory(); err == nil {
		sysUsed = stat.Used
	}
	alerts = append(alerts, t.enforceSystemLimit(now, sysUsed)...)
	return alerts, sysUsed
}

// enforceSystemLimit pauses every eligible tracked process that grew since
// the last Refresh, once usage is over SystemLimit. Each is paused at most
// once per episode (Paused excludes it afterwards), so a sustained
// over-limit condition doesn't emit a new wave of pauses every tick. Must
// be called with t.mu already held.
func (t *Tracker) enforceSystemLimit(now time.Time, used uint64) []Alert {
	if t.SystemLimit == 0 || used == 0 || used <= t.SystemLimit {
		return nil
	}
	var alerts []Alert
	for _, tr := range t.items {
		if tr.Protected || tr.Capped || tr.Paused || now.Before(tr.IgnoreUntil) || !tr.grew {
			continue
		}
		_ = procutil.Pause(tr.Info.PID)
		tr.Paused = true
		tr.PauseReason = ReasonSystemLimit
		alerts = append(alerts, Alert{PID: tr.Info.PID, Name: tr.Info.Name, Usage: tr.Info.RSS, Limit: t.SystemLimit, Reason: ReasonSystemLimit})
	}
	return alerts
}

// Continue resumes a paused process (SIGCONT) and clears its paused flag.
// It also grants a short grace period (resumeGrace) before threshold
// checks apply again — the user just chose to let it run, and its RSS is
// almost certainly still over the limit that got it paused, so without
// the grace it would be re-frozen (with a fresh alert) on the next tick.
func (t *Tracker) Continue(pid int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.items[pid]; ok {
		_ = procutil.Resume(pid)
		tr.Paused = false
		tr.IgnoreUntil = time.Now().Add(resumeGrace)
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
		return fmt.Errorf("%s: %w", name, ErrProtected)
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

	// Uncap only what import mode capped, and clear import state.
	t.endImportLocked()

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

// UncapAll removes every active group cap (including ones import mode
// created), moving members back to the root cgroup and deleting the group
// dirs. Called on shutdown so caps don't silently outlive the app: a
// leftover cgroup keeps enforcing memory.max with nobody managing or
// displaying it, and a later stasis run would show those processes as
// "Live" while the kernel still squeezed them.
func (t *Tracker) UncapAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endImportLocked()
	for lower := range t.groupCaps {
		var pids []int32
		var orig string
		for pid, tr := range t.items {
			if strings.ToLower(tr.Info.Name) == lower {
				pids = append(pids, pid)
				orig = tr.Info.Name
				tr.Capped = false
				tr.CapBytes = 0
			}
		}
		if orig == "" {
			orig = lower // no live member; sanitize(lower) still hits the right dir
		}
		delete(t.groupCaps, lower)
		_ = cgroup.UncapGroup(orig, pids)
	}
	for _, tr := range t.items {
		tr.Protected = false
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

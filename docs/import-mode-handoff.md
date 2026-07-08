# Handoff: Import Mode (protect one group, cap the rest)

**Status:** design agreed, not implemented. This doc is a complete build spec for a fresh session.

## Goal

Let a heavy process (typically `mysqld` doing a large DB import with an 8 GB
buffer pool) get all the RAM it needs, by **capping every *other* monitored
group** while the import runs — then restore everything when it finishes. When
that process is *not* importing, it gets capped at a normal ceiling (e.g. 2 GB)
like any other group.

The trigger is a **manual toggle**, not auto-detection. We explicitly rejected
trying to detect "is this an import?" — `mysqld` looks identical importing vs.
serving, and detecting it would need DB credentials + `SHOW PROCESSLIST`
polling + races. The user knows when they import; one button is reliable and
simple.

We also explicitly rejected **kill-and-restart** of other processes. Killing to
free RAM is pointless here: a cgroup cap already makes the kernel reclaim their
pages and hand them to `mysqld`, and it's fully reversible with no data loss
(no blank browser, no lost editor buffers, no fragile GUI-session re-exec).

## The one-line summary of the flow

1. User toggles **Import mode ON** for a group (e.g. `mysqld`).
2. That group becomes **Protected**: never paused, never capped, never killed by
   any auto-enforcement. Full RAM.
3. Every *other* monitored group gets a **low cgroup cap** → kernel reclaims
   their pages → RAM flows to `mysqld`.
4. Import runs at full speed.
5. User toggles **Import mode OFF**.
6. Other groups are **uncapped** (instant, no restart, state intact).
7. The protected group gets capped at its normal ceiling (e.g. 2 GB).

---

## Current architecture (what exists today)

Read these before touching anything:

- `internal/cgroup/cgroup.go` — cgroup v2 wrapper. `CapGroup(name, maxBytes)`
  creates `/sys/fs/cgroup/stasis/group-<name>/`, sets `memory.high = max*9/10`
  and `memory.max = max`. `JoinGroup`, `UncapGroup` round it out. This layer is
  **done and correct** — reuse as-is.
- `internal/tracker/tracker.go` — owns `map[int32]*Tracked` and `groupCaps
  map[string]uint64` (lowercased name → cap bytes). This is where the real
  logic changes go.
  - `Tracked` struct (line ~19): has `Paused`, `Capped`, `CapBytes`. **Add
    `Protected bool` here.**
  - `Refresh()` (line ~164): per-process threshold check. Line ~182 already
    skips `Capped || Paused || ignored`. **Must also skip `Protected`.**
  - `enforceSystemLimit()` (line ~199): pauses **largest RSS first** (line
    ~215 sort). **BUG for our case:** `mysqld` at 8 GB is the biggest → it's the
    *first* thing frozen under system pressure. The candidate filter at line
    ~211 (`!tr.Capped && !tr.Paused && !ignored`) **must also exclude
    `Protected`.**
  - `CapGroup(name, capBytes)` (line ~262) and `UncapGroup(name)` (line ~289)
    — reuse for capping/uncapping the *other* groups.
  - `Add()` (line ~90) auto-joins a newly-appeared PID into an existing group
    cap via `groupCaps`. Import mode must interact with this correctly (see
    "Newly-appeared processes" below).
- `internal/app/app.go` — Wails-bound layer. Every exported method is callable
  from JS. `CapMemoryGroupGB`, `UncapMemoryGroup` already exist (line ~231).
  `pollLoop` (line ~169) emits `tracker:update` / `tracker:alert` events each
  tick. **Add `EnterImportMode` / `ExitImportMode` exported methods here.**
- `frontend/src/components/Dashboard.jsx` — `GroupRow` (line ~123) renders each
  group with Cap/Uncap/Snooze/Kill buttons. **Add the Import-mode toggle button
  here.** `handleCapGroup`/`handleUncapGroup` (line ~265) show the wiring
  pattern for calling Go methods.
- `frontend/src/components/AlertModal.jsx` — popup on `tracker:alert`. Capped
  and Protected processes emit no alert (they're skipped in `Refresh`), so no
  change strictly required, but see "Optional" below.

Wails binding note: after adding exported Go methods on `App`, the JS bindings
in `frontend/wailsjs/go/app/App.*` are **generated** by `wails dev`/`wails
build`. Run a Wails build (or `wails generate module`) so the new methods appear
for import in the frontend. Don't hand-edit the generated files.

---

## Implementation plan

### 1. Tracker: add `Protected` and import-mode orchestration

In `internal/tracker/tracker.go`:

**a. Add the field** to `Tracked`:
```go
Protected bool // import mode: never auto-paused/capped/killed; keeps full RAM
```

**b. Honor it in `Refresh`** — line ~182, extend the skip:
```go
if tr.Protected || tr.Capped || tr.Paused || now.Before(tr.IgnoreUntil) {
    continue
}
```

**c. Honor it in `enforceSystemLimit`** — line ~211 candidate filter:
```go
if !tr.Protected && !tr.Capped && !tr.Paused && !now.Before(tr.IgnoreUntil) {
    candidates = append(candidates, tr)
}
```

**d. Add orchestration methods.** Two new exported tracker methods:

```go
// EnterImportMode protects the named group (full RAM, untouchable) and caps
// every OTHER currently-tracked group at othersCapBytes combined-per-name so
// the kernel reclaims their memory for the protected group. Returns after all
// caps are applied (best-effort per group). Records the protected name so
// newly-appeared instances stay protected and new other-group members get
// capped.
func (t *Tracker) EnterImportMode(name string, othersCapBytes uint64) error

// ExitImportMode clears protection on name, uncaps every group that
// EnterImportMode capped (restoring them to plain tracking), and caps the
// previously-protected group at normalCapBytes.
func (t *Tracker) ExitImportMode(name string, normalCapBytes uint64) error
```

Implementation notes for these:

- `EnterImportMode` must:
  1. Lowercase `name`; mark every tracked `Tracked` with that name
     `Protected = true`, and if any are `Paused`, resume them (protected means
     it must actually run). Also **remove any existing cap** on the protected
     group — it must be uncapped to use full RAM. That means: if `name` is in
     `groupCaps`, call `cgroup.UncapGroup(name, pids)` and delete it, and clear
     `Capped/CapBytes` on its members.
  2. Collect the distinct other group names (every tracked name ≠ protected
     name), and `CapGroup(otherName, othersCapBytes)` each — reusing the
     existing `CapGroup` logic (which also joins members and resumes them).
  3. Record state so it can be undone and so `Add` behaves (see below). Suggest
     a new field: `importProtected string` (the lowercased protected name, ""
     when off) and a set `importCappedNames map[string]bool` of the other-group
     names import mode capped.
- `ExitImportMode` must:
  1. Clear `Protected` on the named group's members.
  2. For every name in `importCappedNames`, call the existing `UncapGroup` path
     to restore it. **Do not** blindly uncap all of `groupCaps` — a group the
     user manually capped before import mode must stay capped.
  3. Cap the previously-protected group at `normalCapBytes` via `CapGroup`.
  4. Clear `importProtected` / `importCappedNames`.

**e. Newly-appeared processes during import mode.** `Add` (line ~90) currently
auto-joins a new PID into an existing `groupCaps` entry. Extend it so that:
  - A new PID whose name == `importProtected` is marked `Protected = true` (and
    **not** joined to any cap).
  - A new PID whose name is a normally-capped other group still joins that cap
    (existing behavior via `groupCaps` — already works).

This matters because `mysqld` can restart under a new PID mid-session, and
browser tabs spawn constantly.

**Concurrency:** all of this runs under `t.mu` like the rest of the tracker.
`EnterImportMode`/`ExitImportMode` do multiple cgroup writes while holding the
lock — that's consistent with the existing `CapGroup` which already does file
I/O under the lock. Fine for now.

### 2. App layer: expose it to the frontend

In `internal/app/app.go`, add exported methods. Keep the GB-based signature
convention used by `CapMemoryGroupGB` (line ~231):

```go
// EnterImportMode protects `name` (full RAM) and caps every other tracked
// group at othersCapGB each, freeing memory for a heavy job like a DB import.
func (a *App) EnterImportMode(name string, othersCapGB float64) error {
    return a.tracker.EnterImportMode(name, uint64(othersCapGB*1024*1024*1024))
}

// ExitImportMode ends import mode: restores the other groups and caps `name`
// at normalCapGB.
func (a *App) ExitImportMode(name string, normalCapGB float64) error {
    return a.tracker.ExitImportMode(name, uint64(normalCapGB*1024*1024*1024))
}
```

Decide the two numbers. Suggested defaults (make them prompt-driven in the UI,
like `promptCapGB` already does):
- `othersCapGB`: small, e.g. **1–2 GB per other group**. This is the squeeze.
- `normalCapGB`: the protected group's off-import ceiling, e.g. **2 GB**.

`Tracked` already serializes to the frontend (`GetTracked` / `tracker:update`),
so adding `Protected` to the struct automatically surfaces it in JS as
`t.Protected` — the UI can show an "Import mode" badge with zero backend event
work.

### 3. Frontend: the toggle

In `frontend/src/components/Dashboard.jsx`:

- `statusOf` (line ~24) and `groupStatus` (line ~114): add a `protected` status
  ahead of the others, e.g. `if (t.Protected) return {key: 'protected', label:
  'Import mode'}`. Add matching CSS for `.dot.protected` / `.proc-status
  .protected`.
- `GroupRow` (line ~123): add a toggle button next to the Cap button. When
  `group.items.some(t => t.Protected)` show "End import mode"
  (calls `ExitImportMode(group.name, normalCapGB)`); otherwise show "Import
  mode" (calls `EnterImportMode(group.name, othersCapGB)`). Reuse the
  `promptCapGB`-style prompt to pick the numbers, or hardcode sane defaults for
  v1.
- Add the two generated bindings to the import block at the top (they appear
  after a Wails build).

Icon: reuse an existing one from `./icons` (e.g. a shield-ish glyph) or add a
new export there — check what's already available before adding.

### Optional (not required for v1)

- **Cap-event visibility.** Capped/Protected groups emit no popup today
  (skipped in `Refresh`). If the user wants to know when a capped *other* group
  is getting hammered or the kernel OOM-killed a member, read
  `/sys/fs/cgroup/stasis/group-<name>/memory.events` (`high`, `max`, `oom_kill`
  counters) in `pollLoop` and emit an event on delta. Separate feature; skip
  unless asked.
- **AlertModal**: could add an "Enter import mode" button alongside the
  existing "Cap & continue", for the case where a threshold alert fires on
  `mysqld` before the user manually toggled. Nice-to-have.

---

## Test plan

Needs a real Linux box with cgroup v2 (`/sys/fs/cgroup/cgroup.controllers`
present) and permission to write under `/sys/fs/cgroup/stasis` — the app must
run with rights to create cgroups (root or delegated). This is the same
requirement the existing `CapGroup` already has.

1. **Unit-ish (tracker):** with a fake/temp cgroup root or by asserting
   `groupCaps` / `Protected` state transitions:
   - `EnterImportMode("mysqld", 1GB)` → every non-mysqld tracked group is in
     `groupCaps` at 1 GB; mysqld members `Protected==true`, `Capped==false`,
     not in `groupCaps`.
   - A `Refresh()` where mysqld RSS > `Limit` produces **no** alert for mysqld.
   - `enforceSystemLimit` with mysqld as largest RSS **does not** pause mysqld;
     it pauses the next-largest non-protected candidate.
   - `Add` of a new mysqld PID during import mode → `Protected==true`.
   - `ExitImportMode("mysqld", 2GB)` → other groups uncapped (gone from
     `groupCaps`), mysqld now in `groupCaps` at 2 GB, `Protected==false`.
2. **End-to-end (manual, real box):**
   - Start a real large import (or `stress-ng --vm` as a stand-in for a
     memory-hungry process named to match a watched name).
   - Toggle import mode on `mysqld` from the dashboard.
   - Confirm other groups' `memory.max` files show the low cap and their RSS
     drops (kernel reclaim); confirm system headroom rises; confirm the import
     completes without mysqld being paused/killed.
   - Toggle off; confirm other groups' cgroup dirs are removed
     (`UncapGroup`) and mysqld's `memory.max` = 2 GB.
   - Confirm no process was left frozen (check no lingering `SIGSTOP`).

---

## Gotchas / decisions to carry in

- **Protected must clear any existing cap on the protected group.** If `mysqld`
  was already capped at 2 GB when the user enters import mode, entering must
  *uncap* it, or the 8 GB import will hit the old 2 GB ceiling and get
  OOM-killed. This is the single most important correctness point.
- **Only uncap what import mode capped.** Track that set explicitly
  (`importCappedNames`), don't blindly uncap everything in `groupCaps` on exit —
  otherwise a group the user manually capped before import mode gets wrongly
  freed.
- **`enforceSystemLimit` ordering bug is real today**, independent of this
  feature: largest-RSS-first means the biggest process is frozen first, which is
  exactly `mysqld`. The `Protected` filter fixes it for the import case. (A
  broader fix — don't pick DB engines first — is out of scope here.)
- **cgroup caps don't free unreclaimable anon memory.** Capping other groups
  low mostly works because browser/editor memory is largely reclaimable
  (file-backed + swappable). If an "other" group is itself full of
  unreclaimable anon memory and has no swap, the kernel may OOM-kill a member of
  *that* group to hit the low cap. Acceptable (contained to that group), but
  worth a UI warning if caps are set very low. Ensure the box has swap for
  graceful behavior.
- **Shutdown path:** `App.Shutdown` (app.go line ~153) resumes paused
  processes. Import mode uses caps, not pauses, for the protected group — but
  the *other* groups' cgroups should ideally be cleaned up on shutdown too.
  Currently `UncapGroup` is only called on `RemoveByName`/explicit uncap.
  Leftover `/sys/fs/cgroup/stasis/group-*` dirs on crash are harmless and
  re-usable (the kernel drops dead PIDs from them automatically) — probably fine
  to leave, but note it.

---

## Files to touch (checklist)

- [ ] `internal/tracker/tracker.go` — `Protected` field; skip it in `Refresh`
      + `enforceSystemLimit`; `EnterImportMode`/`ExitImportMode`; `Add` handling
      for protected + import-capped names; `importProtected` /
      `importCappedNames` fields.
- [ ] `internal/app/app.go` — `EnterImportMode` / `ExitImportMode` exported
      methods.
- [ ] Wails bindings regenerated (`wails build` / `wails generate module`).
- [ ] `frontend/src/components/Dashboard.jsx` — `protected` status in
      `statusOf`/`groupStatus`; toggle button in `GroupRow`; import bindings.
- [ ] CSS for the `protected` status dot/label (wherever the other `.dot.*` /
      `.proc-status .*` styles live).
- [ ] Tests per test plan.
- [ ] (optional) `AlertModal.jsx` "Enter import mode" button;
      `memory.events`-based cap alerts.

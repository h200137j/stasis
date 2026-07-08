# Handover: stasis

## What this is

Interactive TUI daemon (Go + Bubble Tea) for Ubuntu. Lets you pick running
processes from a filterable list, then watches their RSS memory every 2s.
If a tracked process crosses a configurable threshold, it gets SIGSTOP'd
immediately and the TUI pops a full-screen alert with continue/kill/ignore
options. Repo and Go module were renamed from `mem-monitor` to `stasis` —
this doc exists because every import path changed along with it.

## Current state

Code is written and internally consistent, but **never compiled**. The Go
toolchain in the dev sandbox is broken (`/snap/bin/go` runs but produces no
output and doesn't actually build/download anything — confirmed even
outside the sandbox wrapper). Everything below was verified by hand
against known Bubble Tea / Bubbles / gopsutil v3 APIs, not by `go build`.

**First thing to do in an environment with a working Go toolchain:**

```sh
cd stasis
go mod tidy   # will pull in bubbletea v1.2.4, bubbles v0.20.0, lipgloss v0.13.0, gopsutil v3.24.5
go build -o stasis .
sudo ./stasis --limit-gb 2
```

If `go mod tidy` or `go build` errors, it's most likely version drift in
the three Charm libraries (their APIs have moved before) — the specific
calls to check first are listed under "Likely fragile spots" below.

## File map

```
go.mod                        module stasis, go 1.22
main.go                       flags, root (euid==0) check, SIGINT/SIGTERM handler, wires up tea.Program
internal/procutil/list.go     ListProcesses() via gopsutil, GetMemory(pid)
internal/procutil/signal.go   Pause/Resume/Terminate/Exists via syscall.Kill
internal/tracker/tracker.go   Tracker: mutex-guarded map of tracked PIDs, threshold check + pause logic, Continue/Kill/IgnoreFor/ResumeAllPaused
internal/ui/model.go          root tea.Model, state enum (picker/dashboard/alert), routes Update/View
internal/ui/picker.go         process picker: bubbles/list + custom checkbox delegate
internal/ui/dashboard.go      live tracked-process table, 2s poll loop (tea.Tick -> tickMsg -> refreshCmd -> refreshMsg)
internal/ui/alert.go          full-screen alert view (c/k/i keys)
internal/ui/styles.go         lipgloss styles (red=alert, green=active, dim=inactive)
internal/ui/format.go         humanize() byte formatting, truncate()
internal/ui/messages.go       tea.Msg types shared across the ui package
```

All imports use `stasis/internal/...` — already renamed, no leftover
`mem-monitor` references anywhere (verified with a repo-wide grep after
the rename).

## Architecture notes worth knowing before touching this

- **Pause happens inside `Tracker.Refresh()`**, not in the UI's Update
  loop. The moment RSS crosses the limit, `procutil.Pause` fires
  synchronously, before the `refreshMsg` is even constructed. Don't move
  that pause call into `model.go` — it would add a round-trip of lag
  between detection and freeze.
- **Poll chain**: `dashboardModel.Init()` → `pollCmd()` (a `tea.Tick`) →
  on fire, `tickMsg` → `Update` returns `refreshCmd(tracker)` (does the
  actual gopsutil work) → `refreshMsg` → `handleRefresh` re-arms
  `pollCmd()`. Two separate Cmds (tick vs. refresh) by design, so timing
  and work are independently testable.
- **Alert queue**: if two tracked processes cross the threshold in the
  same poll tick, both alerts queue up; `updateAlert` pops the next one
  after `c`/`k`/`i` is handled instead of dropping it.
- **Shutdown is triple-layered** and deliberately redundant:
  ctrl+c inside `model.go`'s Update, an OS `SIGINT`/`SIGTERM` goroutine in
  `main.go`, and a `defer` in `main.go`. All three call
  `Tracker.ResumeAllPaused()`, which is idempotent. This exists so a
  paused process can never survive the monitor exiting, regardless of how
  it exits.
- `main`'s `model` variable and the live model inside `tea.Program` are
  different `Model` values (Bubble Tea's Update returns new copies), but
  they share the same `*tracker.Tracker` pointer, created once in
  `ui.NewModel` and never reassigned — that's why `model.Tracker()` in
  `main.go` still works after the TUI has been running and mutating its
  own copy for a while.

## Likely fragile spots (check these first if the build breaks)

- `tea.KeyMsg.String()` for spacebar — code assumes it returns `" "`
  (used in `picker.go`'s selection toggle). This has been stable across
  bubbletea versions but is the one input-handling assumption not
  double-checked against a compiler.
- `list.Model.Styles.Title`, `SetShowHelp`, `SetFilteringEnabled`,
  `FilterState()`/`list.Filtering` — bubbles `list` API, stable for a
  while but worth a quick check if `bubbles` gets bumped past v0.20.0.
- `process.MemoryInfoStat.RSS` field name and `process.NewProcess` /
  `process.Processes()` signatures in gopsutil v3 — unlikely to move, but
  unverified here.

## Not done / not tested

- No unit tests exist yet.
- Never run against a live terminal — visual layout (column widths,
  alert box centering) is unverified.
- No `go vet`/`gofmt` pass (toolchain unavailable in this session).

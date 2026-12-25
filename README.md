<div align="center">

# ⏸️ stasis

**Freeze, cap, or squeeze runaway processes before the OOM killer does.**

A Wails (Go + React) desktop app for Ubuntu that lives in the system tray,
watches selected process groups' RSS memory, and intervenes — SIGSTOP,
cgroup v2 memory caps, kernel reclaim, or a protected "import mode" —
before the kernel's OOM killer picks a victim for you.

[![Go](https://img.shields.io/badge/Go-1.22-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Wails](https://img.shields.io/badge/GUI-Wails%20v2-df0000)](https://wails.io)
[![Platform](https://img.shields.io/badge/platform-Ubuntu%2FLinux-E95420?logo=ubuntu&logoColor=white)](#)

</div>

---

## How it works

- **Watch list** — pick process *names* (e.g. `mysqld`, `code`); every
  running instance is grouped and auto-tracked, including ones that
  restart under new PIDs. Persisted across runs.
- **Per-process limit** (default 2 GiB) — any single tracked
  process crossing it is `SIGSTOP`'d synchronously and an alert pops the
  window: resume, cap the group, snooze 5 min, or kill.
- **System reserve** (default 2 GiB) — if total system usage
  climbs past (total RAM − reserve), tracked processes that are *actively
  growing* are paused to arrest the climb.
- **Group caps** — cap a whole group's combined memory with one shared
  cgroup v2 ceiling; the kernel throttles/reclaims instead of freezing.
- **Reclaim** — push a group's cold pages to swap (`memory.reclaim`)
  without pausing or killing anything.
- **Import mode** — protect one group (full RAM, never paused/capped)
  while every other tracked group gets squeezed to a small cap: the setup
  for a huge DB import.
- **Cold restart** (mysqld/mariadbd) — stop the service, truncate its
  InnoDB buffer-pool dump *while it's down* (truncating while it runs gets
  overwritten by the shutdown dump), start it again cold.

On quit, every paused process is resumed and every cap removed; a startup
sweep also clears caps a crashed previous run left behind. Nothing stays
frozen or squeezed behind your back.

## Build

```sh
cd frontend && npm install && npm run build && cd ..
go build -tags webkit2_41,desktop,production -o build/bin/stasis .
```

Or with the Wails CLI: `wails build -tags webkit2_41`.

## Run

Requires **root** (SIGSTOP/SIGKILL on arbitrary PIDs, cgroup writes), but
must be started via `sudo` from your desktop session — the tray icon runs
as your login user in a helper subprocess:

```sh
sudo -E ./build/bin/stasis
```

Both limits are set under "Watch list and limits" and remembered.
`--limit-gb` and `--reserve-gb` override the saved values for one run.

The window starts hidden in the tray (unless the tray is unavailable, in
which case it shows). Closing the window hides it; only the tray's Quit
actually exits.

## Packaging

`packaging/build-deb.sh 0.1.2` builds a .deb that installs to
`/opt/stasis`, adds a desktop entry, and a sudoers rule so sudo-group
members can launch it without a password. First packaged run installs a
login autostart entry automatically (packaged binary only, marker-gated).

## Configuration

| File | Owner | Contents |
| ---- | ----- | -------- |
| `~/.config/stasis/config.json` | you | `watchedNames` — the watch list; `limitGB`, `reserveGB` — the limits |
| `/etc/stasis/config.json` | root | `stopCommands`, `startCommands`, `restartCommands` (legacy compound), `bufferPoolPaths` |

Commands stasis executes as root are read **only** from compiled-in
defaults (XAMPP mysqld/mariadbd) and the root-owned system config — never
from your home directory, so nothing running as your user can plant a
command that stasis would run as root.

## Project layout

| Path                 | Responsibility                                                        |
| -------------------- | --------------------------------------------------------------------- |
| `main.go`            | Flags, root check, Wails window lifecycle, hide-to-tray wiring        |
| `internal/app`       | Wails-bound backend: poll loop, watch list, restart/cold-restart      |
| `internal/tracker`   | Tracked-PID state machine: limits, pause/resume, caps, import mode    |
| `internal/cgroup`    | cgroup v2: group caps, reclaim, startup/shutdown cleanup              |
| `internal/procutil`  | Process listing/scan, RSS reads, signals, system memory               |
| `internal/tray`      | Root ↔ unprivileged tray-helper subprocess over a unix socket        |
| `internal/autostart` | Self-installing login autostart entry (packaged binary only)          |
| `internal/config`    | Split user/system config persistence                                  |
| `frontend/`          | React UI: memory bar, paused-app prompts, per-app actions, watch list and limits        |

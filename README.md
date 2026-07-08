<div align="center">

# ⏸️ stasis

**Freeze runaway processes before the OOM killer does.**

An interactive TUI daemon for Ubuntu that watches selected processes' RSS memory
and pauses (`SIGSTOP`) any that cross a configurable threshold — giving you a
chance to intervene before the kernel's OOM killer steps in and picks the victim
for you.

[![Go](https://img.shields.io/badge/Go-1.22-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Bubble Tea](https://img.shields.io/badge/TUI-Bubble%20Tea-ff69b4)](https://github.com/charmbracelet/bubbletea)
[![Platform](https://img.shields.io/badge/platform-Ubuntu%2FLinux-E95420?logo=ubuntu&logoColor=white)](#)

</div>

---

## Contents

- [How it works](#how-it-works)
- [Build](#build)
- [Run](#run)
- [Usage](#usage)
- [Project layout](#project-layout)

---

## How it works

1. **Pick** the processes you care about from a live, filterable list.
2. **Watch** — stasis samples each tracked process's RSS every 2 seconds.
3. **Freeze** — the instant one crosses your threshold, it's `SIGSTOP`'d
   *synchronously*, before it can grab more memory.
4. **Decide** — a full-screen alert lets you resume, kill, or temporarily
   ignore the offender.

No paused process is ever left frozen in the background: `ctrl+c`, an external
`kill`/`SIGTERM`, or a clean quit all resume everything first.

---

## Build

```sh
go mod tidy
go build -o stasis .
```

## Run

Requires **root** — it sends signals to arbitrary PIDs, including ones it
doesn't own:

```sh
sudo ./stasis --limit-gb 2
```

| Flag         | Default | Description                          |
| ------------ | :-----: | ------------------------------------ |
| `--limit-gb` |   `2`   | Per-process RSS threshold, in GiB.   |

---

## Usage

### 🔍 Picker view — *start screen*

Lists every running process by RSS.

| Key             | Action                                    |
| --------------- | ----------------------------------------- |
| *type*          | Filter by process name                    |
| `space` / `enter` | Toggle a process for monitoring         |
| `ctrl+s`        | Start monitoring the selected processes   |
| `r`             | Rescan the process table                  |
| `q`             | Quit                                      |

### 📊 Dashboard view

Live table of tracked PIDs, RSS, and status — refreshed every 2 seconds.

| Key | Action                                          |
| --- | ----------------------------------------------- |
| `b` | Back to picker (to add more processes)          |
| `q` | Quit (resumes any paused processes first)       |

### 🚨 Alert view

Shown the instant a tracked process is paused for exceeding the threshold.

| Key | Action                                                        |
| --- | ------------------------------------------------------------- |
| `c` | Continue — `SIGCONT`, resume monitoring                       |
| `k` | Terminate — `SIGKILL`                                         |
| `i` | Ignore this PID's threshold for 5 minutes (also resumes it)   |

> **Safe shutdown:** `ctrl+c` at any time — or an external `kill`/`SIGTERM` —
> resumes every paused process before quitting. Nothing stays frozen.

---

## Project layout

| Path                | Responsibility                                                                 |
| ------------------- | ------------------------------------------------------------------------------ |
| `main.go`           | Flag parsing, root check, signal handling, wires up the Bubble Tea program     |
| `internal/procutil` | Process listing (gopsutil) and signal control (`SIGSTOP`/`SIGCONT`/`SIGKILL`)  |
| `internal/tracker`  | Thread-safe tracked-process state, threshold checks, pause/resume/kill/ignore  |
| `internal/ui`       | Bubble Tea state machine: picker → dashboard → alert                           |

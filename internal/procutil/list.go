// Package procutil wraps gopsutil and raw Linux signals into the small
// surface the monitor needs: listing processes, reading RSS, and
// pausing/resuming/killing a PID.
package procutil

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/shirou/gopsutil/v3/process"
)

// Info is a snapshot of one OS process at scan time.
type Info struct {
	PID  int32
	Name string
	RSS  uint64 // resident set size, in bytes
}

// ListProcesses scans every running process and returns their name and RSS,
// heaviest first. Processes that vanish mid-scan or that we can't read
// (permission, zombie, kernel thread) are skipped rather than failing the
// whole scan.
func ListProcesses() ([]Info, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}

	infos := make([]Info, 0, len(procs))
	for _, p := range procs {
		name, err := p.Name()
		if err != nil || name == "" {
			continue
		}
		mem, err := p.MemoryInfo()
		if err != nil || mem == nil {
			continue
		}
		infos = append(infos, Info{PID: p.Pid, Name: name, RSS: mem.RSS})
	}

	sort.Slice(infos, func(i, j int) bool { return infos[i].RSS > infos[j].RSS })
	return infos, nil
}

// FindByNames returns every running process whose name (lowercased) is a
// key of names. It's the cheap periodic-rescan path: it reads only
// /proc/<pid>/comm per process, and touches memory info just for matches —
// unlike ListProcesses, which reads name + memory for every process on the
// system and sorts them. comm truncates names to 15 bytes, so for a
// 15-byte comm that prefixes a watched name it falls back to gopsutil's
// full name resolution before deciding.
func FindByNames(names map[string]bool) []Info {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []Info
	for _, e := range entries {
		pid64, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil {
			continue // not a PID dir
		}
		pid := int32(pid64)
		comm, err := os.ReadFile("/proc/" + e.Name() + "/comm")
		if err != nil {
			continue // vanished mid-scan or unreadable
		}
		name := strings.TrimSpace(string(comm))
		if name == "" {
			continue
		}
		if !names[strings.ToLower(name)] {
			// comm is truncated to 15 bytes; a 15-byte comm that prefixes a
			// watched name may really be that longer process.
			if len(name) != 15 || !anyHasPrefix(names, strings.ToLower(name)) {
				continue
			}
			p, err := process.NewProcess(pid)
			if err != nil {
				continue
			}
			full, err := p.Name()
			if err != nil || !names[strings.ToLower(full)] {
				continue
			}
			name = full
		}
		rss, err := GetMemory(pid)
		if err != nil {
			continue
		}
		out = append(out, Info{PID: pid, Name: name, RSS: rss})
	}
	return out
}

func anyHasPrefix(names map[string]bool, prefix string) bool {
	for n := range names {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

// GetMemory re-reads current RSS for a single PID. Used by the dashboard's
// poll loop instead of a full ListProcesses scan, since only tracked PIDs
// need refreshing every tick.
func GetMemory(pid int32) (uint64, error) {
	p, err := process.NewProcess(pid)
	if err != nil {
		return 0, err
	}
	mem, err := p.MemoryInfo()
	if err != nil {
		return 0, err
	}
	if mem == nil {
		return 0, fmt.Errorf("pid %d: no memory info", pid)
	}
	return mem.RSS, nil
}

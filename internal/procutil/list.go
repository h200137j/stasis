// Package procutil wraps gopsutil and raw Linux signals into the small
// surface the monitor needs: listing processes, reading RSS, and
// pausing/resuming/killing a PID.
package procutil

import (
	"fmt"
	"sort"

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

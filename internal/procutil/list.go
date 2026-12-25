// Package procutil wraps /proc, gopsutil, and raw Linux signals into the small
// surface the monitor needs: listing processes, reading RSS, and
// pausing/resuming/killing a PID.
package procutil

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// Info is a snapshot of one OS process at scan time.
type Info struct {
	PID  int32
	Name string
	RSS  uint64 // resident set size, in bytes
}

// ListProcesses scans every running process and returns their name and RSS,
// heaviest first. Processes that vanish mid-scan or that we can't read are
// skipped rather than failing the whole scan.
func ListProcesses() ([]Info, error) {
	pids, err := listPIDs()
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}

	infos := make([]Info, 0, len(pids))
	for _, pid := range pids {
		name := readComm(pid)
		if name == "" {
			continue
		}
		if len(name) >= maxComm {
			name = fullName(pid, name)
		}
		rss, err := GetMemory(pid)
		if err != nil {
			continue
		}
		infos = append(infos, Info{PID: pid, Name: name, RSS: rss})
	}

	sort.Slice(infos, func(i, j int) bool { return infos[i].RSS > infos[j].RSS })
	return infos, nil
}

// FindByNames returns every running process whose name (lowercased) is a
// key of names. It's the cheap periodic-rescan path: it reads only
// /proc/<pid>/comm per process, and touches memory info just for matches —
// unlike ListProcesses, which reads name + memory for every process on the
// system and sorts them. comm truncates names to 15 bytes, so for a
// 15-byte comm that prefixes a watched name it resolves the full name
// before deciding.
func FindByNames(names map[string]bool) []Info {
	pids, err := listPIDs()
	if err != nil {
		return nil
	}
	var out []Info
	for _, pid := range pids {
		name := readComm(pid)
		if name == "" {
			continue // vanished mid-scan or unreadable
		}
		lower := strings.ToLower(name)
		if !names[lower] {
			if len(name) != maxComm || !anyHasPrefix(names, lower) {
				continue
			}
			name = fullName(pid, name)
			if !names[strings.ToLower(name)] {
				continue
			}
		}
		rss, err := GetMemory(pid)
		if err != nil {
			continue
		}
		out = append(out, Info{PID: pid, Name: name, RSS: rss})
	}
	return out
}

// maxComm is the longest name /proc/<pid>/comm reports for a userspace
// process (the kernel's TASK_COMM_LEN minus the trailing NUL).
const maxComm = 15

// listPIDs returns the PID of every process in /proc, in no particular order.
func listPIDs() ([]int32, error) {
	d, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	pids := make([]int32, 0, len(entries))
	for _, e := range entries {
		if pid, err := strconv.ParseInt(e, 10, 32); err == nil {
			pids = append(pids, int32(pid))
		}
	}
	return pids, nil
}

func procPath(pid int32, file string) string {
	return "/proc/" + strconv.Itoa(int(pid)) + "/" + file
}

// readComm returns the (possibly truncated) process name, or "" if the
// process is gone or unreadable.
func readComm(pid int32) string {
	var buf [128]byte
	n, err := readSmall(procPath(pid, "comm"), buf[:])
	if err != nil {
		return ""
	}
	return string(bytes.TrimSpace(buf[:n]))
}

// fullName expands a truncated comm using the basename of argv[0], keeping
// comm when argv[0] isn't an extension of it (e.g. the process renamed itself).
func fullName(pid int32, comm string) string {
	cmdline, err := os.ReadFile(procPath(pid, "cmdline"))
	if err != nil {
		return comm
	}
	argv0, _, _ := bytes.Cut(cmdline, []byte{0})
	if base := filepath.Base(string(argv0)); strings.HasPrefix(base, comm) {
		return base
	}
	return comm
}

// readSmall reads a small /proc file into buf with a single read, avoiding
// os.ReadFile's heap-allocated buffer and second read-until-EOF.
func readSmall(path string, buf []byte) (int, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(fd)
	for {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EINTR {
			continue
		}
		return max(n, 0), err
	}
}

func anyHasPrefix(names map[string]bool, prefix string) bool {
	for n := range names {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

var pageSize = uint64(os.Getpagesize())

// GetMemory re-reads current RSS for a single PID. Used by the dashboard's
// poll loop instead of a full ListProcesses scan, since only tracked PIDs
// need refreshing every tick. It parses /proc/<pid>/statm directly:
// gopsutil's NewProcess also re-parses the mount table and the process
// create time on every call, which dwarfs the one read we need.
func GetMemory(pid int32) (uint64, error) {
	var buf [256]byte
	n, err := readSmall(procPath(pid, "statm"), buf[:])
	if err != nil {
		return 0, fmt.Errorf("pid %d: read statm: %w", pid, err)
	}
	// Fields are "size resident shared ...", in pages.
	_, rest, _ := bytes.Cut(buf[:n], []byte{' '})
	resident, _, ok := bytes.Cut(rest, []byte{' '})
	if !ok {
		return 0, fmt.Errorf("pid %d: malformed statm", pid)
	}
	pages, err := strconv.ParseUint(string(resident), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("pid %d: parse statm: %w", pid, err)
	}
	return pages * pageSize, nil
}

// Package cgroup caps a process's memory using Linux cgroup v2, as an
// alternative to SIGSTOP: instead of freezing a process outright, it's
// moved into its own cgroup with a memory ceiling, so the kernel throttles
// and reclaims its memory as it approaches the cap, and only kills that
// one cgroup (not the whole system) if it truly can't stay under it.
package cgroup

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// root is where stasis creates one subdirectory per capped PID.
const root = "/sys/fs/cgroup/stasis"

func groupDir(pid int32) string {
	return filepath.Join(root, fmt.Sprintf("pid-%d", pid))
}

// Cap moves pid into its own cgroup and caps its memory at maxBytes.
// memory.high is set a little below maxBytes so the kernel starts
// reclaiming and throttling the process before it hits the hard ceiling,
// smoothing the ramp instead of a sudden cliff. If the process genuinely
// can't stay under memory.max, the kernel's cgroup-scoped OOM killer takes
// it out on its own — contained to this one process, not a system-wide OOM.
func Cap(pid int32, maxBytes uint64) error {
	if err := os.MkdirAll(root, 0755); err != nil {
		return fmt.Errorf("create cgroup root: %w", err)
	}
	dir := groupDir(pid)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create cgroup for pid %d: %w", pid, err)
	}
	highBytes := maxBytes * 9 / 10
	if err := writeFile(filepath.Join(dir, "memory.high"), highBytes); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, "memory.max"), maxBytes); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, "cgroup.procs"), uint64(pid)); err != nil {
		return fmt.Errorf("move pid %d into cgroup: %w", pid, err)
	}
	return nil
}

// Uncap moves pid back to the root cgroup and removes its dedicated
// cgroup. Safe to call even if the process has already exited (the
// process-move step is skipped if it's gone; the directory is still
// cleaned up).
func Uncap(pid int32) error {
	dir := groupDir(pid)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil // never capped, or already cleaned up
	}
	if procAlive(pid) {
		if err := writeFile("/sys/fs/cgroup/cgroup.procs", uint64(pid)); err != nil {
			return fmt.Errorf("move pid %d back to root cgroup: %w", pid, err)
		}
	}
	if err := os.Remove(dir); err != nil {
		return fmt.Errorf("remove cgroup for pid %d: %w", pid, err)
	}
	return nil
}

func procAlive(pid int32) bool {
	_, err := os.Stat(filepath.Join("/proc", strconv.Itoa(int(pid))))
	return err == nil
}

func writeFile(path string, value uint64) error {
	return os.WriteFile(path, []byte(strconv.FormatUint(value, 10)), 0644)
}

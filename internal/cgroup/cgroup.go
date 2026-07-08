// Package cgroup caps a process name's combined memory using Linux
// cgroup v2, as an alternative to SIGSTOP: instead of freezing a process
// outright, every instance of a given name (e.g. all 27 "code" processes)
// shares one cgroup with a memory ceiling, so the kernel throttles and
// reclaims memory as their combined usage approaches the cap, and only
// kills that one cgroup (not the whole system) if it truly can't stay
// under it. The cap is on the group's total, not any single instance.
package cgroup

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// root is where stasis creates one subdirectory per capped process name.
const root = "/sys/fs/cgroup/stasis"

func groupDir(name string) string {
	return filepath.Join(root, "group-"+sanitize(name))
}

// sanitize keeps a process name safe to use as a single path component.
func sanitize(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// CapGroup creates (or updates the limit on) the shared cgroup for every
// process named name, capping their combined memory at maxBytes.
// memory.high is set a little below maxBytes so the kernel starts
// reclaiming and throttling before the hard ceiling, smoothing the ramp
// instead of a sudden cliff. Safe to call again later to change the limit.
func CapGroup(name string, maxBytes uint64) error {
	rootExisted := true
	if _, err := os.Stat(root); os.IsNotExist(err) {
		rootExisted = false
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return fmt.Errorf("create cgroup root: %w", err)
	}
	if !rootExisted {
		// A child only gets real memory.max/memory.high files if this
		// directory delegates the memory controller to its children —
		// enabling it on /sys/fs/cgroup itself does NOT propagate two
		// levels down on its own. Without this, group-* dirs silently end
		// up with no memory.* controller files at all.
		if err := os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("+memory"), 0644); err != nil {
			return fmt.Errorf("enable memory controller on cgroup root: %w", err)
		}
	}
	dir := groupDir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create cgroup for %q: %w", name, err)
	}
	highBytes := maxBytes * 9 / 10
	if err := writeFile(filepath.Join(dir, "memory.high"), highBytes); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "memory.max"), maxBytes)
}

// JoinGroup moves pid into name's shared cgroup. CapGroup must have been
// called first (once) to set it up; JoinGroup is then called once per
// member, including ones that appear later (e.g. a restarted instance).
func JoinGroup(name string, pid int32) error {
	if err := writeFile(filepath.Join(groupDir(name), "cgroup.procs"), uint64(pid)); err != nil {
		return fmt.Errorf("move pid %d into cgroup for %q: %w", pid, name, err)
	}
	return nil
}

// UncapGroup moves every given (still-alive) pid back to the root cgroup
// and removes name's shared cgroup.
func UncapGroup(name string, pids []int32) error {
	dir := groupDir(name)
	for _, pid := range pids {
		if procAlive(pid) {
			_ = writeFile("/sys/fs/cgroup/cgroup.procs", uint64(pid))
		}
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	if err := os.Remove(dir); err != nil {
		return fmt.Errorf("remove cgroup for %q: %w", name, err)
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

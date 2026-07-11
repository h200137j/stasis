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

// ensureRoot creates the stasis cgroup root and delegates the memory
// controller to its children. A child only gets real memory.* files
// (memory.max, memory.high, memory.reclaim, …) if this directory has
// "+memory" in cgroup.subtree_control — enabling it on /sys/fs/cgroup itself
// does NOT propagate two levels down on its own. Idempotent.
func ensureRoot() error {
	rootExisted := true
	if _, err := os.Stat(root); os.IsNotExist(err) {
		rootExisted = false
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return fmt.Errorf("create cgroup root: %w", err)
	}
	if !rootExisted {
		if err := os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("+memory"), 0644); err != nil {
			return fmt.Errorf("enable memory controller on cgroup root: %w", err)
		}
	}
	return nil
}

// Reclaim asks the kernel to reclaim about bytes of memory from name's
// existing cgroup — cold anon pages pushed to swap, clean file-backed pages
// dropped. The cgroup must already exist (the group is capped). Best-effort:
// the kernel reclaims up to bytes, and writing memory.reclaim can report an
// error when it couldn't reach the full amount even though it freed some, so
// callers should treat a returned error as "reclaimed less than asked", not
// "did nothing".
func Reclaim(name string, bytes uint64) error {
	if err := writeFile(filepath.Join(groupDir(name), "memory.reclaim"), bytes); err != nil {
		return fmt.Errorf("reclaim from cgroup for %q: %w", name, err)
	}
	return nil
}

// ReclaimTransient reclaims from a group that has no persistent cap: it
// briefly places the given pids in a temporary, uncapped cgroup (so
// membership alone changes nothing), reclaims, then moves them back to the
// root cgroup and removes the temp dir. Evicted pages stay evicted regardless
// of later membership. Only for uncapped groups — callers with a live cap
// must use Reclaim instead, or this would move the pids out of their cap.
func ReclaimTransient(name string, pids []int32, bytes uint64) error {
	if err := ensureRoot(); err != nil {
		return err
	}
	dir := groupDir(name)
	created := false
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create transient cgroup for %q: %w", name, err)
		}
		created = true
	}
	for _, pid := range pids {
		if procAlive(pid) {
			_ = writeFile(filepath.Join(dir, "cgroup.procs"), uint64(pid))
		}
	}
	reclaimErr := writeFile(filepath.Join(dir, "memory.reclaim"), bytes)
	// Move the pids back to the root cgroup and drop the temp dir (only if we
	// created it — never remove a dir that turned out to already exist).
	for _, pid := range pids {
		if procAlive(pid) {
			_ = writeFile("/sys/fs/cgroup/cgroup.procs", uint64(pid))
		}
	}
	if created {
		_ = os.Remove(dir)
	}
	if reclaimErr != nil {
		return fmt.Errorf("reclaim from transient cgroup for %q: %w", name, reclaimErr)
	}
	return nil
}

// CapGroup creates (or updates the limit on) the shared cgroup for every
// process named name, capping their combined memory at maxBytes.
// memory.high is set a little below maxBytes so the kernel starts
// reclaiming and throttling before the hard ceiling, smoothing the ramp
// instead of a sudden cliff. Safe to call again later to change the limit.
func CapGroup(name string, maxBytes uint64) error {
	if err := ensureRoot(); err != nil {
		return err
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

// CleanupAll removes every leftover stasis group cgroup — from a previous
// run that crashed or was SIGKILLed before its shutdown uncap ran — moving
// any processes still inside back to the root cgroup first. Called once at
// startup; a fresh run starts from "no caps active", matching its own
// in-memory state.
func CleanupAll() error {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil // no stasis root at all: nothing to clean
	}
	if err != nil {
		return fmt.Errorf("read cgroup root: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "group-") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if data, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")); err == nil {
			for _, line := range strings.Fields(string(data)) {
				if pid, err := strconv.ParseUint(line, 10, 32); err == nil {
					_ = writeFile("/sys/fs/cgroup/cgroup.procs", pid)
				}
			}
		}
		_ = os.Remove(dir)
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

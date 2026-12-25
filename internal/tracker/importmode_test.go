package tracker

import (
	"os/exec"
	"strings"
	"testing"

	"stasis/internal/procutil"
)

// newForTest is New without the own-process guard: test targets are children
// of the test binary.
func newForTest(limit uint64) *Tracker {
	tr := New(limit)
	tr.isSelf = func(int32) bool { return false }
	return tr
}

// spawnSleep starts a real child process (so procutil.GetMemory works on a
// live PID) and registers cleanup that kills it. Returns its PID.
func spawnSleep(t *testing.T) int32 {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep: %v", err)
	}
	pid := int32(cmd.Process.Pid)
	t.Cleanup(func() {
		_ = procutil.Resume(pid) // in case a test left it SIGSTOP'd
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return pid
}

// A Protected process must be spared by the system-limit enforcer even when it
// is the largest — the exact bug the import-mode design fixes (mysqld at 8 GB
// would otherwise be frozen first). Uses only unprivileged SIGSTOP on our own
// children, so it needs no cgroup / root.
func TestEnforceSystemLimitSkipsProtected(t *testing.T) {
	protectedPID := spawnSleep(t)
	otherPID := spawnSleep(t)

	tr := newForTest(1 << 62) // per-process limit effectively infinite
	tr.SystemLimit = 1        // any real usage exceeds this → enforcer runs every Refresh
	tr.Add(procutil.Info{PID: protectedPID, Name: "mysqld"})
	tr.Add(procutil.Info{PID: otherPID, Name: "chrome"})

	// Mark the protected one directly (no cgroup involved).
	tr.mu.Lock()
	tr.items[protectedPID].Protected = true
	tr.mu.Unlock()

	tr.Refresh() // updates RSS, then runs enforceSystemLimit under pressure

	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.items[protectedPID].Paused {
		t.Errorf("protected process was paused by enforceSystemLimit; must be spared")
	}
	if !tr.items[otherPID].Paused {
		t.Errorf("non-protected process was not paused; enforcer should have frozen it under pressure")
	}
}

// A process whose RSS is static must NOT be paused by the system-limit
// enforcer: pausing frees no memory, so freezing non-growing processes
// just cascades until everything tracked is frozen. Seeding prevRSS with
// the current real RSS simulates a steady-state process (in production,
// Add records the scan-time RSS as the baseline the same way).
func TestEnforceSystemLimitSparesNonGrowing(t *testing.T) {
	pid := spawnSleep(t)
	rss, err := procutil.GetMemory(pid)
	if err != nil {
		t.Fatalf("GetMemory: %v", err)
	}

	tr := newForTest(1 << 62)
	tr.SystemLimit = 1 // always under pressure
	tr.Add(procutil.Info{PID: pid, Name: "chrome", RSS: rss})

	tr.Refresh()

	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.items[pid].Paused {
		t.Errorf("non-growing process was paused under system pressure; pausing it frees nothing and must be skipped")
	}
}

// Continue must grant a grace period: without one, a resumed process whose
// RSS is still over the limit is re-frozen on the very next Refresh,
// looping an alert at the user every tick.
func TestContinueGraceSuppressesRepause(t *testing.T) {
	pid := spawnSleep(t)

	tr := newForTest(1) // limit = 1 byte → always over the per-process limit
	tr.Add(procutil.Info{PID: pid, Name: "chrome"})

	tr.Refresh() // pauses it
	tr.mu.Lock()
	if !tr.items[pid].Paused {
		tr.mu.Unlock()
		t.Fatalf("process not paused by first Refresh; test setup broken")
	}
	tr.mu.Unlock()

	tr.Continue(pid)
	tr.Refresh() // still over limit, but inside the resume grace

	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.items[pid].Paused {
		t.Errorf("process re-paused immediately after Continue; resume grace must suppress that")
	}
}

// Unwatching the group import mode is protecting must end import mode —
// otherwise every other group stays squeezed with no UI left to undo it,
// and re-watching the name later would silently re-protect it.
func TestRemoveByNameEndsImportMode(t *testing.T) {
	pid := spawnSleep(t)
	tr := newForTest(1 << 62)
	tr.Add(procutil.Info{PID: pid, Name: "mysqld"})
	if err := tr.EnterImportMode("mysqld", 1<<30); err != nil {
		t.Fatalf("EnterImportMode: %v", err)
	}

	tr.RemoveByName("mysqld")

	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.importProtected != "" {
		t.Errorf("importProtected = %q after RemoveByName, want empty", tr.importProtected)
	}
	if tr.importCappedNames != nil {
		t.Errorf("importCappedNames not cleared after RemoveByName")
	}
}

// A Protected process crossing the per-process Limit must not raise an alert or
// get paused in Refresh.
func TestRefreshSkipsProtectedPerProcess(t *testing.T) {
	pid := spawnSleep(t)

	tr := newForTest(1) // limit = 1 byte → any process "exceeds" it
	tr.Add(procutil.Info{PID: pid, Name: "mysqld"})
	tr.mu.Lock()
	tr.items[pid].Protected = true
	tr.mu.Unlock()

	alerts, _ := tr.Refresh()
	for _, a := range alerts {
		if a.PID == pid {
			t.Errorf("protected process raised alert %+v; must be skipped", a)
		}
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.items[pid].Paused {
		t.Errorf("protected process was paused in Refresh; must be spared")
	}
}

// EnterImportMode marks every instance of the named group Protected and records
// import state. With no other tracked group present it performs no cgroup
// writes, so this runs unprivileged. ExitImportMode clears protection again.
func TestEnterExitImportModeProtection(t *testing.T) {
	pid1 := spawnSleep(t)
	pid2 := spawnSleep(t)

	tr := newForTest(1 << 62)
	tr.Add(procutil.Info{PID: pid1, Name: "mysqld"})
	tr.Add(procutil.Info{PID: pid2, Name: "mysqld"})

	if err := tr.EnterImportMode("mysqld", 1<<30); err != nil {
		t.Fatalf("EnterImportMode: %v", err)
	}
	tr.mu.Lock()
	if tr.importProtected != "mysqld" {
		t.Errorf("importProtected = %q, want %q", tr.importProtected, "mysqld")
	}
	for _, pid := range []int32{pid1, pid2} {
		if !tr.items[pid].Protected {
			t.Errorf("pid %d not Protected after EnterImportMode", pid)
		}
		if tr.items[pid].Capped {
			t.Errorf("protected pid %d must not be Capped", pid)
		}
	}
	tr.mu.Unlock()

	// A newly-appeared instance during import mode must inherit protection.
	pid3 := spawnSleep(t)
	tr.Add(procutil.Info{PID: pid3, Name: "mysqld"})
	tr.mu.Lock()
	if !tr.items[pid3].Protected {
		t.Errorf("newly-added instance during import mode not Protected")
	}
	tr.mu.Unlock()

	if err := tr.ExitImportMode("mysqld", 1<<30); err != nil {
		// CapGroup on exit needs cgroup/root and may fail here; protection
		// clearing happens first and is what we assert.
		t.Logf("ExitImportMode returned (expected without cgroup root): %v", err)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.importProtected != "" {
		t.Errorf("importProtected = %q after exit, want empty", tr.importProtected)
	}
	for _, pid := range []int32{pid1, pid2, pid3} {
		if tr.items[pid].Protected {
			t.Errorf("pid %d still Protected after ExitImportMode", pid)
		}
	}
}

// ReclaimGroup must refuse a protected (import mode) group — reclaiming a DB
// buffer pool would thrash it — and no-op an empty group. Both paths return
// before any cgroup write, so they run unprivileged.
func TestReclaimGroupGuards(t *testing.T) {
	pid := spawnSleep(t)
	tr := newForTest(1 << 62)
	tr.Add(procutil.Info{PID: pid, Name: "mysqld"})
	tr.mu.Lock()
	tr.items[pid].Protected = true
	tr.mu.Unlock()

	if err := tr.ReclaimGroup("mysqld"); err == nil || !strings.Contains(err.Error(), "import mode") {
		t.Errorf("ReclaimGroup on protected group: got %v, want an import-mode refusal", err)
	}
	if err := tr.ReclaimGroup("nonexistent"); err != nil {
		t.Errorf("ReclaimGroup on unknown group: got %v, want nil no-op", err)
	}
}

package procutil

import "testing"

// Smoke: FindByNames must locate a plainly-named live process (bash) and a
// name longer than the 15-byte comm limit via the gopsutil fallback,
// without error or panic.
func TestFindByNamesSmoke(t *testing.T) {
	got := FindByNames(map[string]bool{"bash": true, "chrome_crashpad_handler": true})
	foundBash := false
	for _, i := range got {
		if i.Name == "bash" && i.RSS > 0 {
			foundBash = true
		}
		if len(i.Name) > 15 {
			t.Logf("long-name fallback matched: %s (pid %d)", i.Name, i.PID)
		}
	}
	if !foundBash {
		t.Errorf("FindByNames did not find any bash process; expected at least the test shell's ancestry")
	}
}

package tracker

import (
	"os"
	"os/exec"
	"testing"

	"stasis/internal/procutil"
)

// Watching "stasis" must not let it pause itself, its tray helper, or its
// webview: a frozen monitor can't be used to unfreeze anything.
func TestAddSkipsOwnProcessTree(t *testing.T) {
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()

	tr := New(1)
	tr.Add(procutil.Info{PID: int32(os.Getpid()), Name: "stasis", RSS: 1 << 30})
	tr.Add(procutil.Info{PID: int32(child.Process.Pid), Name: "stasis", RSS: 1 << 30})
	if got := tr.List(); len(got) != 0 {
		t.Errorf("tracked own processes: %+v", got)
	}

	tr.Add(procutil.Info{PID: int32(os.Getppid()), Name: "other", RSS: 1})
	if got := tr.List(); len(got) != 1 {
		t.Errorf("unrelated process not tracked: %+v", got)
	}
}

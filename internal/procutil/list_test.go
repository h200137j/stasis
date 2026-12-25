package procutil

import (
	"os"
	"testing"

	"github.com/shirou/gopsutil/v3/process"
)

// The direct /proc readers must agree with gopsutil, which they replaced.
func TestListProcessesMatchesGopsutil(t *testing.T) {
	infos, err := ListProcesses()
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) == 0 {
		t.Fatal("no processes listed")
	}
	for _, i := range infos {
		if i.RSS == 0 {
			continue // kernel threads: kworkers rename themselves constantly
		}
		p, err := process.NewProcess(i.PID)
		if err != nil {
			continue // exited since the scan
		}
		want, err := p.Name()
		if err != nil || want == i.Name {
			continue
		}
		// Re-read before failing: it may have exec'd since the scan.
		if comm := readComm(i.PID); comm != "" && fullName(i.PID, comm) != want {
			t.Errorf("pid %d: name %q, gopsutil says %q", i.PID, i.Name, want)
		}
	}
}

func TestGetMemory(t *testing.T) {
	rss, err := GetMemory(int32(os.Getpid()))
	if err != nil || rss < 1<<20 {
		t.Errorf("own RSS = %d, err %v; want at least 1 MiB", rss, err)
	}
	if _, err := GetMemory(1 << 30); err == nil {
		t.Error("want an error for a PID that can't exist")
	}
}

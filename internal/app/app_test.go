package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"stasis/internal/config"
	"stasis/internal/tracker"
)

func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SUDO_USER", "")
	t.Setenv("SUDO_UID", "")
	t.Setenv("HOME", home)
	return filepath.Join(home, ".config", "stasis", "config.json")
}

func TestLimitsPersistAndFlagsWin(t *testing.T) {
	path := tempHome(t)
	if err := config.SaveWatchedNames([]string{"code"}); err != nil {
		t.Fatal(err)
	}
	a := New(nil, nil)
	if l := a.GetLimits(); l.LimitGB != defaultLimitGB || l.ReserveGB != defaultReserveGB {
		t.Fatalf("defaults = %+v", l)
	}
	if err := a.SetLimits(3.5, 1); err != nil {
		t.Fatal(err)
	}
	if a.tracker.Limit != 3.5*bytesPerGiB || a.tracker.SystemLimit != a.systemTotal-bytesPerGiB {
		t.Errorf("not applied: limit %d, system %d", a.tracker.Limit, a.tracker.SystemLimit)
	}

	if l := New(nil, nil).GetLimits(); l.LimitGB != 3.5 || l.ReserveGB != 1 {
		t.Errorf("saved limits not reloaded: %+v", l)
	}
	flagLimit := 7.0
	if l := New(&flagLimit, nil).GetLimits(); l.LimitGB != 7 || l.ReserveGB != 1 {
		t.Errorf("flag should override only its own limit: %+v", l)
	}

	// Saving either half of the file must keep the other.
	if err := config.SaveWatchedNames([]string{"java"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load()
	if cfg.LimitGB != 3.5 || len(cfg.WatchedNames) != 1 || cfg.WatchedNames[0] != "java" {
		t.Errorf("config after both saves: %+v", cfg)
	}

	// Nonsense in a hand-edited file falls back to the defaults.
	if err := os.WriteFile(path, []byte(`{"limitGB":0.001,"reserveGB":9999}`), 0644); err != nil {
		t.Fatal(err)
	}
	if l := New(nil, nil).GetLimits(); l.LimitGB != defaultLimitGB || l.ReserveGB != defaultReserveGB {
		t.Errorf("invalid saved limits used: %+v", l)
	}
}

func TestSetLimitsRejectsUnsafeValues(t *testing.T) {
	tempHome(t)
	a := New(nil, nil)
	for _, v := range [][2]float64{{0, 2}, {-1, 2}, {2, 0}, {2, 1e6}} {
		if err := a.SetLimits(v[0], v[1]); err == nil {
			t.Errorf("SetLimits(%v) accepted", v)
		}
	}
	if l := a.GetLimits(); l.LimitGB != defaultLimitGB {
		t.Errorf("rejected limits were applied: %+v", l)
	}
}

func TestJournal(t *testing.T) {
	var j journal
	j.addAlerts([]tracker.Alert{
		{Name: "code", Usage: 3 * bytesPerGiB, Limit: 2 * bytesPerGiB, Reason: tracker.ReasonProcessLimit},
		{Name: "code", Usage: 3 * bytesPerGiB, Limit: 2 * bytesPerGiB, Reason: tracker.ReasonProcessLimit},
		{Name: "java", Usage: bytesPerGiB, Limit: 12 * bytesPerGiB, Reason: tracker.ReasonSystemLimit},
	})
	events, _ := j.snapshot()
	if len(events) != 2 {
		t.Fatalf("want one event per app, got %+v", events)
	}
	if !strings.Contains(events[0].Message, "java") || !strings.Contains(events[1].Message, "2 code processes") {
		t.Errorf("unexpected events (newest first): %+v", events)
	}
	for i := 0; i < 200; i++ {
		j.add(false, "x")
		j.sample(uint64(i))
	}
	events, samples := j.snapshot()
	if len(events) != maxEvents || len(samples) != maxHistory || samples[maxHistory-1] != 199 {
		t.Errorf("not bounded: %d events, %d samples", len(events), len(samples))
	}
}

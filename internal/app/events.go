package app

import (
	"fmt"
	"sync"
	"time"

	"stasis/internal/tracker"
)

// Event is one line of the "What happened" list: something stasis did, on
// its own or because the user asked.
type Event struct {
	ID      int64
	Time    int64 // Unix milliseconds
	Pause   bool  // stasis paused something by itself
	Message string
}

const (
	maxEvents  = 50
	maxHistory = 90 // samples of system memory, one per poll
)

// journal keeps recent events and system-memory samples in the backend, so
// a window opened by an alert can show what led up to it: while hidden, the
// frontend receives nothing. In memory only; it starts empty on each run.
type journal struct {
	mu      sync.Mutex
	nextID  int64
	events  []Event // newest first
	samples []uint64
}

func (j *journal) add(pause bool, format string, args ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.nextID++
	e := Event{ID: j.nextID, Time: time.Now().UnixMilli(), Pause: pause, Message: fmt.Sprintf(format, args...)}
	j.events = append([]Event{e}, j.events[:min(len(j.events), maxEvents-1)]...)
}

func (j *journal) sample(used uint64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.samples) >= maxHistory {
		j.samples = j.samples[1:]
	}
	j.samples = append(j.samples, used)
}

// snapshot returns copies, safe to hand to the frontend. Never nil, so they
// arrive in JS as arrays.
func (j *journal) snapshot() ([]Event, []uint64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Event{}, j.events...), append([]uint64{}, j.samples...)
}

// addAlerts records one event per app rather than per process: 27 "code"
// processes paused in the same tick are one thing that happened.
func (j *journal) addAlerts(alerts []tracker.Alert) {
	type key struct {
		name   string
		reason tracker.Reason
	}
	type group struct {
		count        int
		usage, limit uint64
	}
	groups := map[key]*group{}
	var order []key
	for _, al := range alerts {
		k := key{al.Name, al.Reason}
		g := groups[k]
		if g == nil {
			g = &group{limit: al.Limit}
			groups[k] = g
			order = append(order, k)
		}
		g.count++
		g.usage += al.Usage
	}
	for _, k := range order {
		g := groups[k]
		if k.reason == tracker.ReasonSystemLimit {
			j.add(true, "Paused %s at %s: memory in use passed %s.", k.name, gib(g.usage), gib(g.limit))
		} else if g.count == 1 {
			j.add(true, "Paused %s at %s, over the %s limit.", k.name, gib(g.usage), gib(g.limit))
		} else {
			j.add(true, "Paused %d %s processes, each over the %s limit.", g.count, k.name, gib(g.limit))
		}
	}
}

func gib(b uint64) string {
	return fmt.Sprintf("%.1f GiB", float64(b)/bytesPerGiB)
}

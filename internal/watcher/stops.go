package watcher

import (
	"sync"
	"time"
)

// StopWindow is how long after a kill request a container's exit still counts as intentional. Docker waits
// 10 s by default before escalating `docker stop`/`restart` to SIGKILL, so 30 s leaves room for longer timeouts.
const StopWindow = 30 * time.Second

// StopTracker tells a crash from a stop someone asked for. `docker stop`, `docker restart`, `docker kill`,
// `docker rm -f` and compose all send a "kill" event before the container's "die"; a real crash, or the
// kernel's out-of-memory killer, does not.
type StopTracker struct {
	mu    sync.Mutex
	kills map[string]time.Time // container id -> last kill request
}

func NewStopTracker() *StopTracker { return &StopTracker{kills: map[string]time.Time{}} }

// Kill records a kill request for a container.
func (s *StopTracker) Kill(id string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kills[id] = at
	// Keep the map small: forget requests that can no longer match a die.
	for k, t := range s.kills {
		if at.Sub(t) > StopWindow {
			delete(s.kills, k)
		}
	}
}

// Intentional reports whether a container that exited at `at` was asked to stop shortly before, and forgets
// the request so a later crash of the same container isn't mistaken for a stop.
func (s *StopTracker) Intentional(id string, at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.kills[id]
	if !ok {
		return false
	}
	delete(s.kills, id)
	d := at.Sub(t)
	return d >= -time.Second && d <= StopWindow
}

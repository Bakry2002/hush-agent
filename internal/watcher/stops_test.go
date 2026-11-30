package watcher

import (
	"testing"
	"time"
)

func TestStopTracker(t *testing.T) {
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	s := NewStopTracker()

	if s.Intentional("a", base) {
		t.Fatal("a die with no kill before it is a crash")
	}

	s.Kill("a", base)
	if !s.Intentional("a", base.Add(10*time.Second)) {
		t.Fatal("docker stop that escalated to SIGKILL after 10 s is intentional")
	}
	if s.Intentional("a", base.Add(11*time.Second)) {
		t.Fatal("the kill request is used once; a later crash is a crash")
	}

	s.Kill("b", base)
	if s.Intentional("b", base.Add(StopWindow+time.Second)) {
		t.Fatal("an exit long after the kill request is not explained by it")
	}

	s.Kill("c", base)
	if s.Intentional("d", base.Add(time.Second)) {
		t.Fatal("a kill of one container says nothing about another")
	}

	// old requests are dropped as new ones arrive
	s.Kill("e", base.Add(2*StopWindow))
	s.mu.Lock()
	n := len(s.kills)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected only the fresh kill to be kept, got %d", n)
	}
}

package batch

import (
	"testing"
	"time"
)

func TestRepeatsCountedAndFlushOnSize(t *testing.T) {
	var flushes [][]Entry
	b := New(2, time.Hour, func(e []Entry, _ []Event, _ []Change) { flushes = append(flushes, e) })
	t0 := time.Now()
	b.Add(Entry{Fingerprint: "a", FirstSeen: t0, LastSeen: t0, Lines: []string{"x"}})
	b.Add(Entry{Fingerprint: "a", FirstSeen: t0.Add(time.Second), LastSeen: t0.Add(time.Second)})
	b.Add(Entry{Fingerprint: "a", LastSeen: t0.Add(2 * time.Second)})
	if len(flushes) != 0 {
		t.Fatal("flushed before reaching 2 distinct entries")
	}
	b.Add(Entry{Fingerprint: "b"}) // second distinct fingerprint fills the batch
	if len(flushes) != 1 || len(flushes[0]) != 2 {
		t.Fatalf("flushes = %+v", flushes)
	}
	a := flushes[0][0]
	if a.Count != 3 || !a.LastSeen.Equal(t0.Add(2*time.Second)) || a.Lines[0] != "x" {
		t.Errorf("entry a = %+v", a)
	}
}

func TestEmptyFlushSendsNothing(t *testing.T) {
	called := false
	b := New(10, time.Hour, func([]Entry, []Event, []Change) { called = true })
	b.Flush()
	if called {
		t.Error("flushed an empty batch")
	}
	b.AddEvent(Event{Action: "oom"})
	b.Flush()
	if !called {
		t.Error("events alone should flush")
	}
}

func TestChangesAloneFlush(t *testing.T) {
	var got []Change
	b := New(10, time.Hour, func(_ []Entry, _ []Event, c []Change) { got = c })
	b.AddChange(Change{Container: "api", Kind: "deploy", Image: "shop/api:v2.3", PreviousImage: "shop/api:v2.2"})
	b.Flush()
	if len(got) != 1 || got[0].Kind != "deploy" {
		t.Fatalf("got %+v", got)
	}
	got = nil
	b.Flush()
	if got != nil {
		t.Error("changes were sent twice")
	}
}

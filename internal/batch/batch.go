// Package batch collects error entries and container events and flushes them
// as one payload when the batch is full or the interval passes.
package batch

import (
	"context"
	"sync"
	"time"
)

// Entry and Event mirror docs/api.md.
type Entry struct {
	Container   string    `json:"container"`
	ContainerID string    `json:"containerId"`
	Stream      string    `json:"stream"`
	Fingerprint string    `json:"fingerprint"`
	Count       int       `json:"count"`
	FirstSeen   time.Time `json:"firstSeen"`
	LastSeen    time.Time `json:"lastSeen"`
	Lines       []string  `json:"lines"`
}

type Event struct {
	Container   string    `json:"container"`
	ContainerID string    `json:"containerId"`
	Action      string    `json:"action"`
	ExitCode    *int      `json:"exitCode,omitempty"`
	OOMKilled   *bool     `json:"oomKilled,omitempty"` // from docker inspect; nil if unknown
	Time        time.Time `json:"time"`
}

// Change is something that happened to a container: a deploy (new image), a start or a stop.
// Sent so the backend can say "this error started 1 minute after deploying api:v2.3".
type Change struct {
	Container       string    `json:"container"`
	ContainerID     string    `json:"containerId"`
	Kind            string    `json:"kind"` // deploy | start | stop
	Image           string    `json:"image,omitempty"`
	ImageID         string    `json:"imageId,omitempty"`
	PreviousImage   string    `json:"previousImage,omitempty"`
	PreviousImageID string    `json:"previousImageId,omitempty"`
	Time            time.Time `json:"time"`
}

type Batch struct {
	ServerName   string    `json:"serverName"`
	AgentVersion string    `json:"agentVersion"`
	SentAt       time.Time `json:"sentAt"`
	Entries      []Entry   `json:"entries"`
	Events       []Event   `json:"events"`
	Changes      []Change  `json:"changes,omitempty"` // agent 0.4.0+; older backends ignore it
}

type Batcher struct {
	mu       sync.Mutex
	maxSize  int
	interval time.Duration
	entries  map[string]*Entry // by fingerprint
	order    []string
	events   []Event
	changes  []Change
	flush    func([]Entry, []Event, []Change)
}

// New creates a Batcher; flush receives a non-empty set of entries, events and/or changes.
func New(maxSize int, interval time.Duration, flush func([]Entry, []Event, []Change)) *Batcher {
	return &Batcher{
		maxSize:  maxSize,
		interval: interval,
		entries:  map[string]*Entry{},
		flush:    flush,
	}
}

// Add records one occurrence. Repeats of a fingerprint only bump the count.
func (b *Batcher) Add(e Entry) {
	b.mu.Lock()
	if cur, ok := b.entries[e.Fingerprint]; ok {
		cur.Count++
		if e.LastSeen.After(cur.LastSeen) {
			cur.LastSeen = e.LastSeen
		}
		b.mu.Unlock()
		return
	}
	if e.Count == 0 {
		e.Count = 1
	}
	b.entries[e.Fingerprint] = &e
	b.order = append(b.order, e.Fingerprint)
	full := len(b.order) >= b.maxSize
	b.mu.Unlock()
	if full {
		b.Flush()
	}
}

func (b *Batcher) AddEvent(ev Event) {
	b.mu.Lock()
	b.events = append(b.events, ev)
	b.mu.Unlock()
}

func (b *Batcher) AddChange(c Change) {
	b.mu.Lock()
	b.changes = append(b.changes, c)
	b.mu.Unlock()
}

// Flush sends whatever is pending, if anything.
func (b *Batcher) Flush() {
	b.mu.Lock()
	if len(b.order) == 0 && len(b.events) == 0 && len(b.changes) == 0 {
		b.mu.Unlock()
		return
	}
	entries := make([]Entry, 0, len(b.order))
	for _, fp := range b.order {
		entries = append(entries, *b.entries[fp])
	}
	events := b.events
	changes := b.changes
	b.entries = map[string]*Entry{}
	b.order = nil
	b.events = nil
	b.changes = nil
	b.mu.Unlock()
	b.flush(entries, events, changes)
}

// Run flushes every interval until ctx is done, then flushes once more.
func (b *Batcher) Run(ctx context.Context) {
	t := time.NewTicker(b.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			b.Flush()
			return
		case <-t.C:
			b.Flush()
		}
	}
}

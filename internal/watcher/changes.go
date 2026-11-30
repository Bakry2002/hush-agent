package watcher

import (
	"strings"
	"sync"
)

// imageState is what a container (by name) last ran.
type imageState struct {
	Ref string // image as configured, e.g. "shop/api:v2.3"
	ID  string // image id, e.g. "sha256:3f9a..."; identifies the exact build even when the tag stays "latest"
}

// ImageTracker remembers the image each container name last started with, so a start can be
// told apart from a deploy (same name, different image). Containers keep their name across
// `docker compose up -d` / `docker run` re-creations, which is how deploys usually happen.
type ImageTracker struct {
	mu   sync.Mutex
	last map[string]imageState
}

func NewImageTracker() *ImageTracker { return &ImageTracker{last: map[string]imageState{}} }

// Seed records what already-running containers use, without reporting anything.
func (t *ImageTracker) Seed(name, ref, id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.last[name]; !ok {
		t.last[name] = imageState{Ref: ref, ID: id}
	}
}

// Started records a container start and says what kind of change it was:
// "deploy" when the image differs from last time (and the previous image), otherwise "start".
func (t *ImageTracker) Started(name, ref, id string) (kind string, prev imageState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, seen := t.last[name]
	t.last[name] = imageState{Ref: ref, ID: id}
	if !seen {
		return "start", imageState{}
	}
	if prev.ID != "" && id != "" {
		if prev.ID != id {
			return "deploy", prev
		}
		return "start", imageState{}
	}
	if prev.Ref != ref {
		return "deploy", prev
	}
	return "start", imageState{}
}

// ShortImageID turns "sha256:3f9a8c..." into "3f9a8c..." (12 chars), the form `docker images` shows.
func ShortImageID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

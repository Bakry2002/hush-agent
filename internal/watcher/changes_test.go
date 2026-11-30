package watcher

import "testing"

func TestImageTracker(t *testing.T) {
	tr := NewImageTracker()
	tr.Seed("api", "shop/api:v2.2", "sha256:aaa")

	// Restart with the same image: a start, not a deploy.
	if k, _ := tr.Started("api", "shop/api:v2.2", "sha256:aaa"); k != "start" {
		t.Errorf("same image = %s", k)
	}
	// New tag and new build: deploy, and the previous image is reported.
	k, prev := tr.Started("api", "shop/api:v2.3", "sha256:bbb")
	if k != "deploy" || prev.Ref != "shop/api:v2.2" || prev.ID != "sha256:aaa" {
		t.Errorf("new image = %s %+v", k, prev)
	}
	// Same tag ("latest") but a rebuilt image: still a deploy.
	tr.Seed("web", "shop/web:latest", "sha256:111")
	if k, _ := tr.Started("web", "shop/web:latest", "sha256:222"); k != "deploy" {
		t.Errorf("rebuilt latest = %s", k)
	}
	// A container the agent has never seen: a plain start.
	if k, _ := tr.Started("worker", "shop/worker:1", "sha256:x"); k != "start" {
		t.Errorf("new container = %s", k)
	}
	// Seed never overwrites what a start already recorded.
	tr.Seed("worker", "shop/worker:0", "sha256:old")
	if k, _ := tr.Started("worker", "shop/worker:1", "sha256:x"); k != "start" {
		t.Errorf("after seed = %s", k)
	}
	// Without image ids (older Docker APIs), fall back to comparing the reference.
	tr.Seed("db", "postgres:15", "")
	if k, _ := tr.Started("db", "postgres:16", ""); k != "deploy" {
		t.Errorf("ref change without ids = %s", k)
	}
}

func TestShortImageID(t *testing.T) {
	if got := ShortImageID("sha256:3f9a8c7b6d5e4f3a2b1c"); got != "3f9a8c7b6d5e" {
		t.Errorf("got %q", got)
	}
	if got := ShortImageID("abc"); got != "abc" {
		t.Errorf("got %q", got)
	}
}

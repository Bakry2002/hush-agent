// Package watcher follows the logs of every running container and attaches to
// new ones as they start, using the Docker events stream.
package watcher

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bakry2002/hush-agent/internal/batch"
	"github.com/bakry2002/hush-agent/internal/docker"
	"github.com/bakry2002/hush-agent/internal/pipeline"
)

// IgnoreLabel lets users exclude a container: docker run --label quietlogs.ignore=true ...
const IgnoreLabel = "quietlogs.ignore"

type Watcher struct {
	dc       *docker.Client
	only     []string // container names; empty = all
	selfID   string
	out      chan<- pipeline.Input
	onEvent  func(batch.Event)
	onChange func(batch.Change)
	images   *ImageTracker
	stops    *StopTracker
	log      *slog.Logger

	mu       sync.Mutex
	watching map[string]string // id -> name
}

func New(dc *docker.Client, only []string, out chan<- pipeline.Input, onEvent func(batch.Event), onChange func(batch.Change), log *slog.Logger) *Watcher {
	self, _ := os.Hostname() // inside a container this is its short id
	return &Watcher{
		dc:       dc,
		only:     only,
		selfID:   self,
		out:      out,
		onEvent:  onEvent,
		onChange: onChange,
		images:   NewImageTracker(),
		stops:    NewStopTracker(),
		log:      log,
		watching: map[string]string{},
	}
}

// Watching returns the number of containers currently followed.
func (w *Watcher) Watching() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.watching)
}

// Run blocks until ctx is cancelled, reconnecting to Docker with backoff.
func (w *Watcher) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		since := time.Now()
		if err := w.attachRunning(ctx, since); err != nil {
			w.log.Error("cannot list containers", "err", err)
		} else {
			backoff = time.Second
			err = w.dc.Events(ctx, since, func(e docker.Event) { w.handle(ctx, e) })
			if ctx.Err() != nil {
				return
			}
			w.log.Warn("docker events stream ended, reconnecting", "err", err)
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (w *Watcher) attachRunning(ctx context.Context, since time.Time) error {
	cs, err := w.dc.ListRunning(ctx)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if w.wanted(c.ID, c.Name(), c.Labels) {
			w.images.Seed(c.Name(), c.Image, c.ImageID)
		}
		w.attach(ctx, c.ID, since)
	}
	return nil
}

// reportStart tells the backend a watched container started, and whether it runs a new image (a deploy).
func (w *Watcher) reportStart(ctx context.Context, id string, at time.Time) {
	d, err := w.dc.Inspect(ctx, id)
	if err != nil {
		return
	}
	name := strings.TrimPrefix(d.Name, "/")
	if !w.wanted(id, name, d.Config.Labels) {
		return
	}
	kind, prev := w.images.Started(name, d.Config.Image, d.Image)
	c := batch.Change{Container: name, ContainerID: docker.ShortID(id), Kind: kind, Image: d.Config.Image, ImageID: ShortImageID(d.Image), Time: at.UTC()}
	if kind == "deploy" {
		c.PreviousImage = prev.Ref
		c.PreviousImageID = ShortImageID(prev.ID)
		w.log.Info("deploy detected", "container", name, "from", prev.Ref, "to", d.Config.Image)
	}
	w.onChange(c)
}

func (w *Watcher) handle(ctx context.Context, e docker.Event) {
	id := e.Actor.ID
	name := e.Actor.Attributes["name"]
	switch e.Action {
	case "start":
		w.reportStart(ctx, id, e.Time())
		if !w.attach(ctx, id, e.Time()) {
			// A restarting container may still be held by its previous log stream; retry once.
			go func() {
				select {
				case <-time.After(2 * time.Second):
					w.attach(ctx, id, e.Time())
				case <-ctx.Done():
				}
			}()
		}
	case "kill":
		// docker stop / restart / kill / rm -f, or compose: the coming exit was asked for.
		w.stops.Kill(id, e.Time())
	case "die":
		code, err := strconv.Atoi(e.Actor.Attributes["exitCode"])
		if err != nil || !w.wanted(id, name, e.Actor.Attributes) {
			return
		}
		if code == 0 || w.stops.Intentional(id, e.Time()) {
			// A stop someone asked for (even if it took SIGKILL to finish): part of the change timeline, not an error.
			w.onChange(batch.Change{Container: name, ContainerID: docker.ShortID(id), Kind: "stop", Image: e.Actor.Attributes["image"], Time: e.Time().UTC()})
			return
		}
		ev := batch.Event{Container: name, ContainerID: docker.ShortID(id), Action: "die", ExitCode: &code, Time: e.Time().UTC()}
		// Exit 137 only means SIGKILL. Ask Docker whether it was really an out-of-memory kill.
		if d, err := w.dc.Inspect(ctx, id); err == nil {
			oom := d.State.OOMKilled
			ev.OOMKilled = &oom
		}
		w.onEvent(ev)
	case "oom":
		if w.wanted(id, name, e.Actor.Attributes) {
			w.onEvent(batch.Event{Container: name, ContainerID: docker.ShortID(id), Action: e.Action, Time: e.Time().UTC()})
		}
		// "restart" is only sent for `docker restart`, a command someone ran; its "start" already records the change.
	}
}

func (w *Watcher) wanted(id, name string, labels map[string]string) bool {
	if w.selfID != "" && strings.HasPrefix(id, w.selfID) {
		return false // never watch our own logs
	}
	if strings.EqualFold(labels[IgnoreLabel], "true") {
		return false
	}
	return len(w.only) == 0 || slices.Contains(w.only, name)
}

// attach starts following a container. It returns false only if the container
// was already being followed.
func (w *Watcher) attach(ctx context.Context, id string, since time.Time) bool {
	w.mu.Lock()
	if _, ok := w.watching[id]; ok {
		w.mu.Unlock()
		return false
	}
	w.watching[id] = "" // reserve before the slow inspect
	w.mu.Unlock()

	release := func() {
		w.mu.Lock()
		delete(w.watching, id)
		w.mu.Unlock()
	}

	d, err := w.dc.Inspect(ctx, id)
	if err != nil {
		w.log.Warn("inspect failed", "container", docker.ShortID(id), "err", err)
		release()
		return true
	}
	name := strings.TrimPrefix(d.Name, "/")
	if !w.wanted(id, name, d.Config.Labels) {
		release()
		return true
	}
	w.mu.Lock()
	w.watching[id] = name
	w.mu.Unlock()

	go func() {
		defer release()
		w.follow(ctx, id, name, d.Config.Tty, d.HostConfig.LogConfig.Type, since)
	}()
	return true
}

func (w *Watcher) follow(ctx context.Context, id, name string, tty bool, driver string, since time.Time) {
	rc, err := w.dc.Logs(ctx, id, since)
	if err != nil {
		w.log.Warn("cannot read logs", "container", name, "logDriver", driver,
			"hint", "json-file, local and journald work; other drivers need Docker's dual logging", "err", err)
		return
	}
	defer rc.Close()
	w.log.Info("watching container", "container", name, "id", docker.ShortID(id), "tty", tty)

	short := docker.ShortID(id)
	err = docker.ReadLines(rc, tty, func(l docker.Line) {
		select {
		case w.out <- pipeline.Input{Container: name, ContainerID: short, Stream: l.Stream, Time: l.Time, Text: l.Text}:
		case <-ctx.Done():
		}
	})
	if err != nil && ctx.Err() == nil {
		w.log.Warn("log stream error", "container", name, "err", err)
	}
	w.log.Info("stopped watching container", "container", name)
}

// Running returns the running containers this agent is allowed to see, for heartbeats.
func (w *Watcher) Running(ctx context.Context) ([]docker.Container, error) {
	cs, err := w.dc.ListRunning(ctx)
	if err != nil {
		return nil, err
	}
	out := cs[:0]
	for _, c := range cs {
		if w.wanted(c.ID, c.Name(), c.Labels) {
			out = append(out, c)
		}
	}
	return out, nil
}

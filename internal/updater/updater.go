// Package updater replaces a running agent container with one on the newest image, keeping all its settings.
//
// It runs as `quietlogs-agent update` in a short-lived container started from the NEW image, so the
// code doing the update is always the latest. It copies the old container's settings (API key,
// endpoint, mounts, restart policy, network, labels), minus the defaults that came from the old
// image, so new image defaults apply. If the new container doesn't stay up, the old one is restored.
package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bakry2002/hush-agent/internal/docker"
)

// Engine is the subset of the Docker client the updater needs (faked in tests).
type Engine interface {
	InspectRaw(ctx context.Context, nameOrID string) (docker.RawContainer, error)
	InspectImage(ctx context.Context, ref string) (docker.RawImage, error)
	Pull(ctx context.Context, ref string) error
	Rename(ctx context.Context, id, name string) error
	Stop(ctx context.Context, id string, timeout time.Duration) error
	Start(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
	Create(ctx context.Context, name string, body map[string]any) (string, error)
	ListRunning(ctx context.Context) ([]docker.Container, error)
}

type Options struct {
	Name   string        // container to update; default "quietlogs-agent", else the only running agent container
	Image  string        // image to move to; default: the container's image with the tag set to "latest"
	Self   string        // this updater's own container id (its hostname), never treated as the agent
	Force  bool          // recreate even if already on the newest image
	Settle time.Duration // how long the new container must stay up
	Poll   time.Duration
	Now    func() time.Time
	Sleep  func(time.Duration)
}

type Result struct {
	Updated   bool
	FromImage string // image id
	ToImage   string
}

func (o *Options) defaults() {
	if o.Name == "" {
		o.Name = "quietlogs-agent"
	}
	if o.Settle == 0 {
		o.Settle = 8 * time.Second
	}
	if o.Poll == 0 {
		o.Poll = time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
}

// Run performs the update and writes progress for a person to out.
func Run(ctx context.Context, e Engine, o Options, out io.Writer) (Result, error) {
	o.defaults()
	say := func(f string, a ...any) { fmt.Fprintf(out, f+"\n", a...) }

	old, err := findAgent(ctx, e, o)
	if err != nil {
		return Result{}, err
	}
	ref := o.Image
	if ref == "" {
		var current string
		if err := json.Unmarshal(old.Config["Image"], &current); err != nil || current == "" {
			return Result{}, fmt.Errorf("can't tell which image %s runs; pass --image", strings.TrimPrefix(old.Name, "/"))
		}
		ref = Latest(current)
	}
	// Read the old image before pulling: once the tag moves, newer Docker versions can't look it up by id.
	oldImg, oldImgErr := e.InspectImage(ctx, old.Image)
	say("Checking %s for a newer version...", ref)
	pullErr := e.Pull(ctx, ref)
	img, err := e.InspectImage(ctx, ref)
	if pullErr != nil {
		if err != nil {
			return Result{}, pullErr
		}
		say("Couldn't check the registry (%v); using the %s image already on this server.", pullErr, ref)
	} else if err != nil {
		return Result{}, err
	}
	res := Result{FromImage: old.Image, ToImage: img.ID}
	if img.ID == old.Image && !o.Force {
		say("Already up to date. Nothing to do.")
		return res, nil
	}
	if oldImgErr != nil {
		// The old image is gone (usually because `docker run --pull always` moved the tag first).
		// Treat everything the image itself defines as image defaults, so the new image's values apply.
		oldImg = imageDefaults(old, img)
	}
	body, err := createBody(old, oldImg, ref)
	if err != nil {
		return res, err
	}

	name := strings.TrimPrefix(old.Name, "/")
	backup := fmt.Sprintf("%s-old-%d", name, o.Now().Unix())
	say("Stopping the current agent (kept as %s until the new one is up)...", backup)
	if err := e.Rename(ctx, old.ID, backup); err != nil {
		return res, fmt.Errorf("rename old container: %w", err)
	}
	if err := e.Stop(ctx, old.ID, 15*time.Second); err != nil {
		_ = e.Rename(ctx, old.ID, name)
		return res, fmt.Errorf("stop old container: %w", err)
	}

	restore := func(newID string, cause error) error {
		if newID != "" {
			_ = e.Remove(ctx, newID)
		}
		_ = e.Rename(ctx, old.ID, name)
		if err := e.Start(ctx, old.ID); err != nil {
			return fmt.Errorf("%w; restoring the old agent also failed: %v (start it with: docker start %s)", cause, err, name)
		}
		return fmt.Errorf("%w. The old agent is running again, nothing changed", cause)
	}

	say("Starting the new agent...")
	id, err := e.Create(ctx, name, body)
	if err != nil {
		return res, restore("", fmt.Errorf("create new container: %w", err))
	}
	if err := e.Start(ctx, id); err != nil {
		return res, restore(id, fmt.Errorf("start new container: %w", err))
	}
	if err := waitUp(ctx, e, id, o); err != nil {
		return res, restore(id, err)
	}
	if err := e.Remove(ctx, old.ID); err != nil {
		say("Updated, but couldn't remove the old container: %v. Remove it with: docker rm %s", err, backup)
	} else {
		say("Done. The agent is updated and running with the same settings.")
	}
	res.Updated = true
	return res, nil
}

// findAgent looks up o.Name; when that name doesn't exist (e.g. a Compose project named it
// "myapp-quietlogs-agent-1"), it uses the one running container on a quietlogs-agent image.
func findAgent(ctx context.Context, e Engine, o Options) (docker.RawContainer, error) {
	c, err := e.InspectRaw(ctx, o.Name)
	if err == nil {
		return c, nil
	}
	if o.Name != "quietlogs-agent" {
		return c, fmt.Errorf("no container named %q: %w", o.Name, err)
	}
	running, lerr := e.ListRunning(ctx)
	if lerr != nil {
		return c, fmt.Errorf("no container named %q: %w", o.Name, err)
	}
	var found []docker.Container
	for _, r := range running {
		if strings.Contains(r.Image, "quietlogs-agent") && (o.Self == "" || !strings.HasPrefix(r.ID, o.Self)) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 1:
		return e.InspectRaw(ctx, found[0].ID)
	case 0:
		return c, fmt.Errorf("no Hush agent container found on this server. Is it running? (docker ps)")
	default:
		names := make([]string, len(found))
		for i, f := range found {
			names[i] = f.Name()
		}
		return c, fmt.Errorf("several agent containers are running (%s); pick one with --name", strings.Join(names, ", "))
	}
}

// Latest swaps a version tag for "latest" ("ghcr.io/x/agent:0.3.0" -> "ghcr.io/x/agent:latest").
// Digest-pinned references are kept as they are.
func Latest(ref string) string {
	if strings.Contains(ref, "@") {
		return ref
	}
	slash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > slash {
		ref = ref[:colon]
	}
	return ref + ":latest"
}

// waitUp requires the container to be running (not restarting) for o.Settle.
func waitUp(ctx context.Context, e Engine, id string, o Options) error {
	for waited := time.Duration(0); waited < o.Settle; waited += o.Poll {
		if err := ctx.Err(); err != nil {
			return err
		}
		o.Sleep(o.Poll)
		c, err := e.InspectRaw(ctx, id)
		if err != nil {
			return fmt.Errorf("check new container: %w", err)
		}
		if !c.State.Running || c.State.Restarting {
			return fmt.Errorf("the new agent stopped right after starting (exit code %d)", c.State.ExitCode)
		}
	}
	return nil
}

// Settings that belong to the old container instance or are recomputed by Docker.
var dropConfig = []string{"Hostname", "Image"}

// Settings that come from the image; when they equal the OLD image's values they are left out,
// so the new image's values apply.
var fromImage = []string{"Cmd", "Entrypoint", "Healthcheck", "WorkingDir", "User", "ExposedPorts", "Volumes", "StopSignal", "Shell", "OnBuild"}

func createBody(old docker.RawContainer, oldImg docker.RawImage, ref string) (map[string]any, error) {
	body := map[string]any{}
	for k, v := range old.Config {
		body[k] = v
	}
	for _, k := range dropConfig {
		delete(body, k)
	}
	for _, k := range fromImage {
		if a, ok := old.Config[k]; ok && sameJSON(a, oldImg.Config[k]) {
			delete(body, k)
		}
	}
	if env, err := minus(old.Config["Env"], oldImg.Config["Env"]); err != nil {
		return nil, err
	} else {
		body["Env"] = env
	}
	if labels, err := minusLabels(old.Config["Labels"], oldImg.Config["Labels"]); err != nil {
		return nil, err
	} else {
		body["Labels"] = labels
	}
	body["Image"] = ref
	body["HostConfig"] = old.HostConfig
	return body, nil
}

// imageDefaults guesses the old image's defaults when that image can't be inspected: the container's
// values for every setting the new image defines (same env keys and label keys, entrypoint, healthcheck, ...).
// The install command never sets these, so they are image defaults, not user settings.
func imageDefaults(old docker.RawContainer, newImg docker.RawImage) docker.RawImage {
	guess := docker.RawImage{Config: map[string]json.RawMessage{}}
	for _, k := range fromImage {
		if _, ok := newImg.Config[k]; ok {
			guess.Config[k] = old.Config[k]
		}
	}
	var env, newEnv []string
	_ = json.Unmarshal(old.Config["Env"], &env)
	_ = json.Unmarshal(newImg.Config["Env"], &newEnv)
	keys := map[string]bool{}
	for _, kv := range newEnv {
		keys[strings.SplitN(kv, "=", 2)[0]] = true
	}
	var defaults []string
	for _, kv := range env {
		if keys[strings.SplitN(kv, "=", 2)[0]] {
			defaults = append(defaults, kv)
		}
	}
	guess.Config["Env"], _ = json.Marshal(defaults)
	var labels, newLabels map[string]string
	_ = json.Unmarshal(old.Config["Labels"], &labels)
	_ = json.Unmarshal(newImg.Config["Labels"], &newLabels)
	same := map[string]string{}
	for k := range newLabels {
		if v, ok := labels[k]; ok {
			same[k] = v
		}
	}
	guess.Config["Labels"], _ = json.Marshal(same)
	return guess
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}

// minus returns the container's env entries that the old image didn't set itself.
func minus(container, image json.RawMessage) ([]string, error) {
	var c, i []string
	if len(container) > 0 {
		if err := json.Unmarshal(container, &c); err != nil {
			return nil, fmt.Errorf("read env: %w", err)
		}
	}
	if len(image) > 0 {
		_ = json.Unmarshal(image, &i)
	}
	skip := map[string]bool{}
	for _, v := range i {
		skip[v] = true
	}
	out := []string{}
	for _, v := range c {
		if !skip[v] {
			out = append(out, v)
		}
	}
	return out, nil
}

func minusLabels(container, image json.RawMessage) (map[string]string, error) {
	c, i := map[string]string{}, map[string]string{}
	if len(container) > 0 && string(container) != "null" {
		if err := json.Unmarshal(container, &c); err != nil {
			return nil, fmt.Errorf("read labels: %w", err)
		}
	}
	if len(image) > 0 {
		_ = json.Unmarshal(image, &i)
	}
	for k, v := range i {
		if c[k] == v {
			delete(c, k)
		}
	}
	return c, nil
}

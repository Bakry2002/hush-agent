package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bakry2002/hush-agent/internal/docker"
)

type fake struct {
	containers map[string]*docker.RawContainer // by id
	names      map[string]string               // name -> id
	images     map[string]docker.RawImage      // by ref or id
	pulled     []string
	calls      []string
	created    map[string]any
	failStart  bool // new container exits right away
	running    []docker.Container
}

func raw(m map[string]any) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range m {
		b, _ := json.Marshal(v)
		out[k] = b
	}
	return out
}

func newFake() *fake {
	oldImg := docker.RawImage{ID: "sha256:old", Config: raw(map[string]any{
		"Env":         []string{"PATH=/bin", "QUIETLOGS_HEALTH_ADDR=127.0.0.1:8080"},
		"Entrypoint":  []string{"/quietlogs-agent"},
		"Labels":      map[string]string{"org.opencontainers.image.version": "0.3.0"},
		"Healthcheck": map[string]any{"Test": []string{"CMD", "/quietlogs-agent", "health"}},
	})}
	newImg := docker.RawImage{ID: "sha256:new", Config: raw(map[string]any{"Env": []string{"PATH=/bin"}})}
	f := &fake{
		containers: map[string]*docker.RawContainer{},
		names:      map[string]string{},
		images:     map[string]docker.RawImage{"sha256:old": oldImg, "ghcr.io/x/quietlogs-agent:latest": newImg, "sha256:new": newImg},
	}
	c := &docker.RawContainer{
		ID: "aaa111", Name: "/quietlogs-agent", Image: "sha256:old",
		Config: raw(map[string]any{
			"Hostname":    "aaa111",
			"Image":       "ghcr.io/x/quietlogs-agent:0.3.0",
			"Env":         []string{"PATH=/bin", "QUIETLOGS_HEALTH_ADDR=127.0.0.1:8080", "QUIETLOGS_API_KEY=ql_live_secret", "QUIETLOGS_ENDPOINT=https://x.convex.site"},
			"Entrypoint":  []string{"/quietlogs-agent"},
			"Labels":      map[string]string{"org.opencontainers.image.version": "0.3.0", "team": "ops"},
			"Healthcheck": map[string]any{"Test": []string{"CMD", "/quietlogs-agent", "health"}},
		}),
		HostConfig: json.RawMessage(`{"Binds":["/var/run/docker.sock:/var/run/docker.sock:ro"],"RestartPolicy":{"Name":"unless-stopped"}}`),
	}
	c.State.Running = true
	f.containers[c.ID] = c
	f.names["quietlogs-agent"] = c.ID
	return f
}

func (f *fake) lookup(n string) (*docker.RawContainer, bool) {
	if id, ok := f.names[n]; ok {
		n = id
	}
	c, ok := f.containers[n]
	return c, ok
}
func (f *fake) InspectRaw(_ context.Context, n string) (docker.RawContainer, error) {
	c, ok := f.lookup(n)
	if !ok {
		return docker.RawContainer{}, errors.New("404 no such container")
	}
	return *c, nil
}
func (f *fake) InspectImage(_ context.Context, ref string) (docker.RawImage, error) {
	i, ok := f.images[ref]
	if !ok {
		return i, errors.New("no such image")
	}
	return i, nil
}
func (f *fake) Pull(_ context.Context, ref string) error {
	f.pulled = append(f.pulled, ref)
	return nil
}
func (f *fake) Rename(_ context.Context, id, name string) error {
	f.calls = append(f.calls, "rename "+id+" "+name)
	for k, v := range f.names {
		if v == id {
			delete(f.names, k)
		}
	}
	f.names[name] = id
	f.containers[id].Name = "/" + name
	return nil
}
func (f *fake) Stop(_ context.Context, id string, _ time.Duration) error {
	f.calls = append(f.calls, "stop "+id)
	f.containers[id].State.Running = false
	return nil
}
func (f *fake) Start(_ context.Context, id string) error {
	f.calls = append(f.calls, "start "+id)
	c := f.containers[id]
	c.State.Running = !(f.failStart && id == "new999")
	if !c.State.Running {
		c.State.ExitCode = 1
	}
	return nil
}
func (f *fake) Remove(_ context.Context, id string) error {
	f.calls = append(f.calls, "remove "+id)
	for k, v := range f.names {
		if v == id {
			delete(f.names, k)
		}
	}
	delete(f.containers, id)
	return nil
}
func (f *fake) Create(_ context.Context, name string, body map[string]any) (string, error) {
	if _, taken := f.names[name]; taken {
		return "", fmt.Errorf("409 name %s in use", name)
	}
	f.calls = append(f.calls, "create "+name)
	f.created = body
	f.containers["new999"] = &docker.RawContainer{ID: "new999", Name: "/" + name, Image: "sha256:new"}
	f.names[name] = "new999"
	return "new999", nil
}
func (f *fake) ListRunning(context.Context) ([]docker.Container, error) { return f.running, nil }

func opts() Options {
	t := time.Unix(1700000000, 0)
	return Options{Settle: 3 * time.Second, Poll: time.Second, Now: func() time.Time { return t }, Sleep: func(time.Duration) {}}
}

func TestUpdateReplacesContainerKeepingSettings(t *testing.T) {
	f := newFake()
	var out bytes.Buffer
	res, err := Run(context.Background(), f, opts(), &out)
	if err != nil {
		t.Fatal(err, out.String())
	}
	if !res.Updated {
		t.Fatal("expected an update")
	}
	if got := strings.Join(f.pulled, ","); got != "ghcr.io/x/quietlogs-agent:latest" {
		t.Fatalf("pulled %q, want the :latest of the pinned 0.3.0 image", got)
	}
	want := []string{"rename aaa111 quietlogs-agent-old-1700000000", "stop aaa111", "create quietlogs-agent", "start new999", "remove aaa111"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls:\n%v\nwant:\n%v", f.calls, want)
	}
	b := f.created
	if b["Image"] != "ghcr.io/x/quietlogs-agent:latest" {
		t.Fatalf("image %v", b["Image"])
	}
	env := b["Env"].([]string)
	if strings.Join(env, " ") != "QUIETLOGS_API_KEY=ql_live_secret QUIETLOGS_ENDPOINT=https://x.convex.site" {
		t.Fatalf("env %v (image defaults must be dropped, user settings kept)", env)
	}
	if l := b["Labels"].(map[string]string); len(l) != 1 || l["team"] != "ops" {
		t.Fatalf("labels %v", l)
	}
	for _, k := range []string{"Hostname", "Entrypoint", "Healthcheck"} {
		if _, ok := b[k]; ok {
			t.Fatalf("%s should come from the new image", k)
		}
	}
	if !strings.Contains(string(b["HostConfig"].(json.RawMessage)), "unless-stopped") {
		t.Fatal("host config (mounts, restart policy) must be copied")
	}
	if _, ok := f.lookup("quietlogs-agent"); !ok {
		t.Fatal("new container must have the original name")
	}
}

func TestUpdateNoopWhenCurrent(t *testing.T) {
	f := newFake()
	f.containers["aaa111"].Image = "sha256:new"
	var out bytes.Buffer
	res, err := Run(context.Background(), f, opts(), &out)
	if err != nil || res.Updated || len(f.calls) != 0 {
		t.Fatalf("res=%v err=%v calls=%v", res, err, f.calls)
	}
	if !strings.Contains(out.String(), "Already up to date") {
		t.Fatal(out.String())
	}
}

func TestUpdateRollsBackWhenNewAgentDies(t *testing.T) {
	f := newFake()
	f.failStart = true
	var out bytes.Buffer
	_, err := Run(context.Background(), f, opts(), &out)
	if err == nil || !strings.Contains(err.Error(), "old agent is running again") {
		t.Fatalf("err = %v", err)
	}
	c, ok := f.lookup("quietlogs-agent")
	if !ok || c.ID != "aaa111" || !c.State.Running {
		t.Fatalf("old agent not restored: %+v", c)
	}
	if _, ok := f.containers["new999"]; ok {
		t.Fatal("broken new container must be removed")
	}
}

func TestFindsComposeNamedAgentButNotItself(t *testing.T) {
	f := newFake()
	f.Rename(context.Background(), "aaa111", "shop-quietlogs-agent-1")
	f.calls = nil
	f.running = []docker.Container{
		{ID: "aaa111", Names: []string{"/shop-quietlogs-agent-1"}, Image: "ghcr.io/x/quietlogs-agent:0.3.0"},
		{ID: "self77", Names: []string{"/eager_bohr"}, Image: "ghcr.io/x/quietlogs-agent:latest"},
		{ID: "ccc", Names: []string{"/api"}, Image: "shop/api"},
	}
	o := opts()
	o.Self = "self77"
	var out bytes.Buffer
	if _, err := Run(context.Background(), f, o, &out); err != nil {
		t.Fatal(err)
	}
	if f.calls[2] != "create shop-quietlogs-agent-1" {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestLatest(t *testing.T) {
	for in, want := range map[string]string{
		"ghcr.io/x/agent:0.3.0":       "ghcr.io/x/agent:latest",
		"ghcr.io/x/agent":             "ghcr.io/x/agent:latest",
		"localhost:5000/agent":        "localhost:5000/agent:latest",
		"ghcr.io/x/agent@sha256:abcd": "ghcr.io/x/agent@sha256:abcd",
	} {
		if got := Latest(in); got != want {
			t.Errorf("Latest(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOldImageGoneUsesNewImageKeysAsDefaults(t *testing.T) {
	f := newFake()
	delete(f.images, "sha256:old") // `docker run --pull always` moved the tag; old image can't be inspected
	f.images["ghcr.io/x/quietlogs-agent:latest"] = docker.RawImage{ID: "sha256:new", Config: raw(map[string]any{
		"Env":         []string{"PATH=/usr/bin", "QUIETLOGS_HEALTH_ADDR=127.0.0.1:9000"},
		"Entrypoint":  []string{"/quietlogs-agent"},
		"Labels":      map[string]string{"org.opencontainers.image.version": "0.4.0"},
		"Healthcheck": map[string]any{"Test": []string{"CMD", "/quietlogs-agent", "health"}},
	})}
	var out bytes.Buffer
	if _, err := Run(context.Background(), f, opts(), &out); err != nil {
		t.Fatal(err)
	}
	b := f.created
	if env := strings.Join(b["Env"].([]string), " "); env != "QUIETLOGS_API_KEY=ql_live_secret QUIETLOGS_ENDPOINT=https://x.convex.site" {
		t.Fatalf("env %q", env)
	}
	if l := b["Labels"].(map[string]string); len(l) != 1 || l["team"] != "ops" {
		t.Fatalf("labels %v", l)
	}
	if _, ok := b["Healthcheck"]; ok {
		t.Fatal("healthcheck should come from the new image")
	}
}

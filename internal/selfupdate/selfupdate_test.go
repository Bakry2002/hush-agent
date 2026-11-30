package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/bakry2002/hush-agent/internal/docker"
)

type fake struct {
	containers map[string]docker.RawContainer
	images     map[string]docker.RawImage
	pullErr    error
	created    map[string]any
	calls      []string
}

func cfg(m map[string]any) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range m {
		b, _ := json.Marshal(v)
		out[k] = b
	}
	return out
}

func newFake() *fake {
	self := docker.RawContainer{
		ID: "abc123def456", Name: "/quietlogs-agent", Image: "sha256:old",
		Config:     cfg(map[string]any{"Image": "ghcr.io/x/quietlogs-agent:latest"}),
		HostConfig: json.RawMessage(`{"Binds":["/run/user/1000/docker.sock:/var/run/docker.sock:ro"]}`),
	}
	self.State.Running = true
	return &fake{
		containers: map[string]docker.RawContainer{"abc123def456": self},
		images:     map[string]docker.RawImage{"ghcr.io/x/quietlogs-agent:latest": {ID: "sha256:new"}},
	}
}

func (f *fake) InspectRaw(_ context.Context, n string) (docker.RawContainer, error) {
	for id, c := range f.containers {
		if strings.HasPrefix(id, n) || strings.TrimPrefix(c.Name, "/") == n {
			return c, nil
		}
	}
	return docker.RawContainer{}, errors.New("404")
}
func (f *fake) InspectImage(_ context.Context, ref string) (docker.RawImage, error) {
	if i, ok := f.images[ref]; ok {
		return i, nil
	}
	return docker.RawImage{}, errors.New("404")
}
func (f *fake) Pull(_ context.Context, ref string) error {
	f.calls = append(f.calls, "pull "+ref)
	return f.pullErr
}
func (f *fake) Create(_ context.Context, name string, body map[string]any) (string, error) {
	f.calls = append(f.calls, "create "+name)
	f.created = body
	return "upd1", nil
}
func (f *fake) Start(_ context.Context, id string) error {
	f.calls = append(f.calls, "start "+id)
	return nil
}
func (f *fake) Remove(_ context.Context, id string) error {
	f.calls = append(f.calls, "remove "+id)
	for k, c := range f.containers {
		if k == id || strings.TrimPrefix(c.Name, "/") == id {
			delete(f.containers, k)
		}
	}
	return nil
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func manager(f *fake, version string, locked bool) *Manager {
	m := New(f, version, "unix:///var/run/docker.sock", "abc123def456", locked, quiet)
	m.Init(context.Background())
	return m
}

func reply(on bool, latest string) Reply { return Reply{AutoUpdate: on, LatestAgentVersion: latest} }

func TestStartsUpdaterWhenOnAndNewer(t *testing.T) {
	f := newFake()
	m := manager(f, "0.4.0", false)
	if s := m.Status(); !s.Capable || s.Reason != "" {
		t.Fatalf("status %+v", s)
	}
	target, ok := m.due(reply(true, "0.5.0"))
	if !ok || target != "0.5.0" {
		t.Fatal("update should be due")
	}
	m.Update(context.Background(), target)
	want := "pull ghcr.io/x/quietlogs-agent:latest|remove quietlogs-agent-updater|create quietlogs-agent-updater|start upd1"
	if got := strings.Join(f.calls, "|"); got != want {
		t.Fatalf("calls %s", got)
	}
	b := f.created
	if b["Image"] != "ghcr.io/x/quietlogs-agent:latest" {
		t.Fatalf("image %v", b["Image"])
	}
	if strings.Join(b["Cmd"].([]string), " ") != "update --name quietlogs-agent --image ghcr.io/x/quietlogs-agent:latest" {
		t.Fatalf("cmd %v", b["Cmd"])
	}
	binds := b["HostConfig"].(map[string]any)["Binds"].([]string)
	if binds[0] != "/run/user/1000/docker.sock:/var/run/docker.sock" {
		t.Fatalf("the updater must mount the same host socket: %v", binds)
	}
	if s := m.Status(); s.LastAttemptAt == nil || s.LastError != "" {
		t.Fatalf("status %+v", s)
	}
	if _, ok := m.due(reply(true, "0.5.0")); ok {
		t.Fatal("must not try the same version again right away")
	}
}

func TestNothingHappensUnlessAllowed(t *testing.T) {
	cases := map[string]struct {
		version string
		locked  bool
		r       Reply
	}{
		"switch off (the default)":     {"0.4.0", false, reply(false, "0.5.0")},
		"locked off on the server":     {"0.4.0", true, reply(true, "0.5.0")},
		"already latest":               {"0.5.0", false, reply(true, "0.5.0")},
		"newer than the announced one": {"0.6.0", false, reply(true, "0.5.0")},
		"dev build":                    {"dev", false, reply(true, "0.5.0")},
		"garbage version from backend": {"0.4.0", false, reply(true, "latest; rm -rf /")},
	}
	for name, c := range cases {
		f := newFake()
		m := manager(f, c.version, c.locked)
		if _, ok := m.due(c.r); ok {
			t.Errorf("%s: update should not be due", name)
		}
		m.OnHeartbeatReply(context.Background(), mustJSON(c.r))
		time.Sleep(10 * time.Millisecond)
		if len(f.calls) != 0 {
			t.Errorf("%s: unexpected calls %v", name, f.calls)
		}
	}
	m := manager(newFake(), "0.4.0", true)
	if s := m.Status(); !s.Locked {
		t.Fatal("locked must be reported so the dashboard can say so")
	}
}

func TestNotCapableExplainsWhy(t *testing.T) {
	for name, mk := range map[string]func() *Manager{
		"tcp docker host": func() *Manager {
			m := New(newFake(), "0.4.0", "tcp://socket-proxy:2375", "abc123def456", false, quiet)
			m.Init(context.Background())
			return m
		},
		"not in a container": func() *Manager {
			m := New(newFake(), "0.4.0", "unix:///var/run/docker.sock", "my-laptop", false, quiet)
			m.Init(context.Background())
			return m
		},
	} {
		m := mk()
		s := m.Status()
		if s.Capable || s.Reason == "" {
			t.Errorf("%s: %+v", name, s)
		}
		if _, ok := m.due(reply(true, "9.0.0")); ok {
			t.Errorf("%s: must not update", name)
		}
	}
}

func TestImageNotPublishedYetRetriesQuietly(t *testing.T) {
	f := newFake()
	f.images["ghcr.io/x/quietlogs-agent:latest"] = docker.RawImage{ID: "sha256:old"}
	m := manager(f, "0.4.0", false)
	target, _ := m.due(reply(true, "0.5.0"))
	m.Update(context.Background(), target)
	if strings.Contains(strings.Join(f.calls, "|"), "create") {
		t.Fatal("no updater when the registry has nothing new")
	}
	if s := m.Status(); s.LastError != "" {
		t.Fatalf("not an error: %+v", s)
	}
	m.now = func() time.Time { return time.Now().Add(NotPublishedRetry + time.Minute) }
	if _, ok := m.due(reply(true, "0.5.0")); !ok {
		t.Fatal("should try again after a while")
	}
}

func TestPullFailureIsReported(t *testing.T) {
	f := newFake()
	f.pullErr = errors.New("registry unreachable")
	f.images["ghcr.io/x/quietlogs-agent:latest"] = docker.RawImage{ID: "sha256:old"} // nothing newer on the server
	m := manager(f, "0.4.0", false)
	target, _ := m.due(reply(true, "0.5.0"))
	m.Update(context.Background(), target)
	if s := m.Status(); !strings.Contains(s.LastError, "registry unreachable") {
		t.Fatalf("status %+v", s)
	}
	if strings.Contains(strings.Join(f.calls, "|"), "create") {
		t.Fatal("no updater without a newer image")
	}

	// A newer image already on the server (pulled by hand, or an air-gapped setup) is used.
	f2 := newFake()
	f2.pullErr = errors.New("registry unreachable")
	m2 := manager(f2, "0.4.0", false)
	target, _ = m2.due(reply(true, "0.5.0"))
	m2.Update(context.Background(), target)
	if !strings.Contains(strings.Join(f2.calls, "|"), "start upd1") {
		t.Fatalf("calls %v", f2.calls)
	}
}

func TestFailedUpdaterFromLastTimeIsReportedAndKept(t *testing.T) {
	f := newFake()
	u := docker.RawContainer{ID: "upd0", Name: "/" + UpdaterName, Created: time.Now().Add(-time.Minute),
		Config: cfg(map[string]any{"Labels": map[string]string{labelTarget: "0.5.0"}})}
	u.State.ExitCode = 1
	f.containers["upd0"] = u
	m := manager(f, "0.4.0", false)
	s := m.Status()
	if !strings.Contains(s.LastError, "Updating to 0.5.0 didn't finish") || !strings.Contains(s.LastError, "docker logs "+UpdaterName) {
		t.Fatalf("status %+v", s)
	}
	if _, ok := f.containers["upd0"]; !ok {
		t.Fatal("failed updater is kept for docker logs")
	}
	if _, ok := m.due(reply(true, "0.5.0")); ok {
		t.Fatal("must wait before retrying a version that just failed (no restart loop)")
	}
	if _, ok := m.due(reply(true, "0.5.1")); !ok {
		t.Fatal("a newer fix release can be tried right away")
	}
}

func TestSuccessfulUpdaterIsCleanedUp(t *testing.T) {
	f := newFake()
	u := docker.RawContainer{ID: "upd0", Name: "/" + UpdaterName, Created: time.Now()}
	f.containers["upd0"] = u
	m := manager(f, "0.5.0", false)
	if _, ok := f.containers["upd0"]; ok {
		t.Fatal("finished updater should be removed")
	}
	if s := m.Status(); s.LastError != "" || s.LastAttemptAt == nil {
		t.Fatalf("status %+v", s)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.5.0", "0.4.0", true}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.99.0", true}, {"0.4.0", "0.4.0", false}, {"0.3.9", "0.4.0", false}, {"0.5.0", "dev", false}, {"v0.5.0", "0.4.0", false}} {
		if Newer(c.a, c.b) != c.want {
			t.Errorf("Newer(%s, %s) != %v", c.a, c.b, c.want)
		}
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

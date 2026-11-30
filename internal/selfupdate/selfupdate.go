// Package selfupdate lets the agent install a new version of itself, only when the user turned
// automatic updates on for this server in the dashboard, and never when QUIETLOGS_AUTO_UPDATE=false.
//
// How: when the heartbeat reply says a newer version exists, the agent pulls its own image's
// :latest tag and starts a short-lived "quietlogs-agent-updater" container from it running
// `quietlogs-agent update` (package updater), which replaces this container and rolls back if the
// new one doesn't stay up. The backend only says "a newer version exists"; the image always comes
// from the agent's own image name, never from the backend.
package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bakry2002/hush-agent/internal/docker"
	"github.com/bakry2002/hush-agent/internal/updater"
)

const (
	UpdaterName = "quietlogs-agent-updater"
	labelTarget = "quietlogs.update.target"
	// After a failed attempt, wait this long before trying the same version again.
	RetryAfter = time.Hour
	// When the backend already announces a version the registry doesn't serve yet.
	NotPublishedRetry = 15 * time.Minute
)

type Engine interface {
	InspectRaw(ctx context.Context, nameOrID string) (docker.RawContainer, error)
	InspectImage(ctx context.Context, ref string) (docker.RawImage, error)
	Pull(ctx context.Context, ref string) error
	Create(ctx context.Context, name string, body map[string]any) (string, error)
	Start(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
}

// Status goes into every heartbeat so the dashboard can show what's possible and what happened.
type Status struct {
	Capable       bool       `json:"capable"`
	Locked        bool       `json:"locked"`
	Reason        string     `json:"reason,omitempty"`
	LastAttemptAt *time.Time `json:"lastAttemptAt,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
}

// Reply is the part of the heartbeat response this package reads.
type Reply struct {
	AutoUpdate         bool   `json:"autoUpdate"`
	LatestAgentVersion string `json:"latestAgentVersion"`
}

type Manager struct {
	e        Engine
	version  string
	locked   bool
	sockPath string // where the agent reaches Docker inside its container
	self     string // this container's id prefix (its hostname)
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	status   Status
	busy     bool
	tried    map[string]time.Time // target version -> don't try again before
	selfName string
	selfRef  string // image reference the agent was started from
	selfImg  string // image id it runs
	hostSock string // the socket's path on the host
}

// New: dockerHost is DOCKER_HOST ("unix:///var/run/docker.sock"); self is os.Hostname().
func New(e Engine, version, dockerHost, self string, locked bool, log *slog.Logger) *Manager {
	m := &Manager{e: e, version: version, locked: locked, self: self, log: log, now: time.Now, tried: map[string]time.Time{}}
	if u, err := url.Parse(dockerHost); err == nil && u.Scheme == "unix" {
		m.sockPath = u.Path
	}
	m.status.Locked = locked
	return m
}

// Init finds this agent's own container and the host path of the Docker socket, and reads how the
// last automatic update went. Without these the agent can't update itself and says why.
func (m *Manager) Init(ctx context.Context) {
	reason := m.detect(ctx)
	m.mu.Lock()
	m.status.Capable = reason == ""
	m.status.Reason = reason
	m.mu.Unlock()
	if reason == "" && m.checkLast(ctx) {
		// Usually the updater that just started this agent, finishing up. Look again once it's done.
		go func() {
			select {
			case <-time.After(30 * time.Second):
				m.checkLast(ctx)
			case <-ctx.Done():
			}
		}()
	}
}

func (m *Manager) detect(ctx context.Context) string {
	if m.sockPath == "" {
		return "The agent reaches Docker through DOCKER_HOST, not the mounted socket, so it can't start the updater."
	}
	if m.self == "" {
		return "The agent isn't running in a Docker container."
	}
	c, err := m.e.InspectRaw(ctx, m.self)
	if err != nil {
		return "The agent isn't running in a Docker container (or its hostname was changed)."
	}
	var ref string
	_ = json.Unmarshal(c.Config["Image"], &ref)
	if ref == "" {
		return "Can't tell which image the agent runs."
	}
	host := hostSocket(c.HostConfig, m.sockPath)
	if host == "" {
		return "Can't find where the Docker socket is mounted from."
	}
	m.mu.Lock()
	m.selfName = strings.TrimPrefix(c.Name, "/")
	m.selfRef = ref
	m.selfImg = c.Image
	m.hostSock = host
	m.mu.Unlock()
	return ""
}

// hostSocket finds the host side of the mount that puts the Docker socket at target.
func hostSocket(hostConfig json.RawMessage, target string) string {
	var hc struct {
		Binds  []string `json:"Binds"`
		Mounts []struct {
			Type   string `json:"Type"`
			Source string `json:"Source"`
			Target string `json:"Target"`
		} `json:"Mounts"`
	}
	if json.Unmarshal(hostConfig, &hc) != nil {
		return ""
	}
	for _, b := range hc.Binds {
		parts := strings.Split(b, ":")
		if len(parts) >= 2 && parts[1] == target {
			return parts[0]
		}
	}
	for _, mt := range hc.Mounts {
		if mt.Type == "bind" && mt.Target == target {
			return mt.Source
		}
	}
	return ""
}

// checkLast reads the updater container left from the previous try: a successful one is removed,
// a failed one is kept (for `docker logs`) and reported, and that version waits RetryAfter.
// It returns true while that updater is still running.
func (m *Manager) checkLast(ctx context.Context) bool {
	c, err := m.e.InspectRaw(ctx, UpdaterName)
	if err != nil {
		return false
	}
	if c.State.Running {
		return true
	}
	var labels map[string]string
	_ = json.Unmarshal(c.Config["Labels"], &labels)
	target := labels[labelTarget]
	m.mu.Lock()
	defer m.mu.Unlock()
	at := c.Created
	m.status.LastAttemptAt = &at
	if c.State.ExitCode == 0 {
		m.status.LastError = ""
		_ = m.e.Remove(ctx, c.ID)
		return false
	}
	m.status.LastError = fmt.Sprintf("Updating to %s didn't finish (updater exit code %d), so the agent kept the old version. Details: docker logs %s", orUnknown(target), c.State.ExitCode, UpdaterName)
	if target != "" {
		m.tried[target] = at.Add(RetryAfter)
	}
	return false
}

func orUnknown(s string) string {
	if s == "" {
		return "a new version"
	}
	return s
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// OnHeartbeatReply is given each heartbeat response body; it starts an update in the background when one is due.
func (m *Manager) OnHeartbeatReply(ctx context.Context, body []byte) {
	var r Reply
	if json.Unmarshal(body, &r) != nil {
		return
	}
	if target, ok := m.due(r); ok {
		go m.Update(ctx, target)
	}
}

// due reports whether to update now, and to which version.
func (m *Manager) due(r Reply) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !r.AutoUpdate || m.locked || !m.status.Capable || m.busy || !Newer(r.LatestAgentVersion, m.version) {
		return "", false
	}
	if until, ok := m.tried[r.LatestAgentVersion]; ok && m.now().Before(until) {
		return "", false
	}
	m.busy = true
	return r.LatestAgentVersion, true
}

// Update pulls the new image and starts the updater. On success the updater stops this process.
func (m *Manager) Update(ctx context.Context, target string) {
	defer func() {
		m.mu.Lock()
		m.busy = false
		m.mu.Unlock()
	}()
	m.checkLast(ctx)
	m.mu.Lock()
	ref, selfImg, name, sock := updater.Latest(m.selfRef), m.selfImg, m.selfName, m.hostSock
	m.mu.Unlock()

	fail := func(retry time.Duration, msg string) {
		m.mu.Lock()
		now := m.now()
		m.tried[target] = now.Add(retry)
		if msg != "" {
			m.status.LastAttemptAt = &now
			m.status.LastError = msg
		}
		m.mu.Unlock()
		if msg != "" {
			m.log.Warn("automatic update failed", "target", target, "err", msg)
		}
	}

	m.log.Info("automatic update: downloading the new agent", "target", target, "image", ref)
	pullErr := m.e.Pull(ctx, ref)
	img, err := m.e.InspectImage(ctx, ref)
	switch {
	case pullErr != nil && (err != nil || img.ID == selfImg):
		fail(RetryAfter, fmt.Sprintf("Couldn't download %s: %v", ref, pullErr))
		return
	case pullErr != nil:
		m.log.Warn("automatic update: couldn't reach the registry; using the newer image already on this server", "err", pullErr)
	case err != nil:
		fail(RetryAfter, fmt.Sprintf("Couldn't read %s after downloading it: %v", ref, err))
		return
	}
	if img.ID == selfImg {
		// The release is announced but its image isn't published yet (or this tag is pinned). Try later, quietly.
		m.log.Info("automatic update: no newer image yet", "image", ref)
		fail(NotPublishedRetry, "")
		return
	}
	_ = m.e.Remove(ctx, UpdaterName) // a failed updater from an earlier try
	id, err := m.e.Create(ctx, UpdaterName, map[string]any{
		"Image":      ref,
		"Cmd":        []string{"update", "--name", name, "--image", ref},
		"Env":        []string{"DOCKER_HOST=unix:///var/run/docker.sock"},
		"Labels":     map[string]string{"quietlogs.updater": "1", labelTarget: target},
		"HostConfig": map[string]any{"Binds": []string{sock + ":/var/run/docker.sock"}},
	})
	if err != nil {
		fail(RetryAfter, fmt.Sprintf("Couldn't create the updater: %v", err))
		return
	}
	now := m.now()
	m.mu.Lock()
	m.status.LastAttemptAt = &now
	m.status.LastError = ""
	m.tried[target] = now.Add(RetryAfter) // if the updater fails, checkLast reports it after the restart
	m.mu.Unlock()
	if err := m.e.Start(ctx, id); err != nil {
		_ = m.e.Remove(ctx, id)
		fail(RetryAfter, fmt.Sprintf("Couldn't start the updater: %v", err))
		return
	}
	m.log.Info("automatic update: updater started; this agent will be replaced", "target", target)
}

var semver = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// Newer reports whether latest is a higher release than current. Dev builds never update.
func Newer(latest, current string) bool {
	a, b := semver.FindStringSubmatch(latest), semver.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// Hostname is os.Hostname, which inside a container is its short id.
func Hostname() string {
	h, _ := os.Hostname()
	return h
}

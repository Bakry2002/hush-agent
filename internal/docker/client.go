// Package docker is a minimal Docker Engine API client built on net/http.
// It only implements what the agent needs: info, list, inspect, events and logs,
// plus the few write calls `quietlogs-agent update` uses to replace its own container (write.go).
package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	http *http.Client
	base string // e.g. http://docker
}

// New accepts DOCKER_HOST values like unix:///var/run/docker.sock or tcp://127.0.0.1:2375.
func New(host string) (*Client, error) {
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("parse DOCKER_HOST %q: %w", host, err)
	}
	tr := &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second}
	base := ""
	switch u.Scheme {
	case "unix":
		sock := u.Path
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
		base = "http://docker"
	case "tcp", "http":
		base = "http://" + u.Host
	default:
		return nil, fmt.Errorf("unsupported DOCKER_HOST scheme %q (use unix:// or tcp://)", u.Scheme)
	}
	// No client timeout: logs and events are long-lived streams. Callers use contexts.
	return &Client{http: &http.Client{Transport: tr}, base: base}, nil
}

type Info struct {
	Name          string `json:"Name"`
	ServerVersion string `json:"ServerVersion"`
	LoggingDriver string `json:"LoggingDriver"`
}

type Container struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	State   string            `json:"State"`
	Labels  map[string]string `json:"Labels"`
}

// Name returns the container name without the leading slash.
func (c Container) Name() string {
	if len(c.Names) == 0 {
		return ShortID(c.ID)
	}
	return strings.TrimPrefix(c.Names[0], "/")
}

type ContainerDetails struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Image  string `json:"Image"` // image id ("sha256:...")
	Config struct {
		Tty    bool              `json:"Tty"`
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		OOMKilled bool `json:"OOMKilled"`
		ExitCode  int  `json:"ExitCode"`
	} `json:"State"`
	HostConfig struct {
		LogConfig struct {
			Type string `json:"Type"`
		} `json:"LogConfig"`
	} `json:"HostConfig"`
}

type Event struct {
	Type   string `json:"Type"`
	Action string `json:"Action"`
	Actor  struct {
		ID         string            `json:"ID"`
		Attributes map[string]string `json:"Attributes"`
	} `json:"Actor"`
	TimeNano int64 `json:"timeNano"`
}

func (e Event) Time() time.Time { return time.Unix(0, e.TimeNano) }

func ShortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (c *Client) get(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	return c.do(ctx, http.MethodGet, path, q, nil)
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body io.Reader) (*http.Response, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("docker %s: %s: %s", path, resp.Status, strings.TrimSpace(string(body)))
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.get(ctx, path, q)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Info(ctx context.Context) (Info, error) {
	var i Info
	err := c.getJSON(ctx, "/info", nil, &i)
	return i, err
}

func (c *Client) ListRunning(ctx context.Context) ([]Container, error) {
	var cs []Container
	err := c.getJSON(ctx, "/containers/json", nil, &cs)
	return cs, err
}

func (c *Client) Inspect(ctx context.Context, id string) (ContainerDetails, error) {
	var d ContainerDetails
	err := c.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &d)
	return d, err
}

// Events streams container start/kill/die/oom events until ctx is cancelled or the stream breaks.
func (c *Client) Events(ctx context.Context, since time.Time, fn func(Event)) error {
	filters, _ := json.Marshal(map[string][]string{
		"type":  {"container"},
		"event": {"start", "kill", "die", "oom"},
	})
	q := url.Values{"filters": {string(filters)}}
	if !since.IsZero() {
		q.Set("since", strconv.FormatInt(since.Unix(), 10))
	}
	resp, err := c.get(ctx, "/events", q)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(bufio.NewReader(resp.Body))
	for {
		var e Event
		if err := dec.Decode(&e); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("events stream: %w", err)
		}
		fn(e)
	}
}

// Logs opens a follow-mode log stream with timestamps. The caller must close the body.
// For non-TTY containers the stream is multiplexed; see Demux.
func (c *Client) Logs(ctx context.Context, id string, since time.Time) (io.ReadCloser, error) {
	q := url.Values{
		"follow":     {"1"},
		"stdout":     {"1"},
		"stderr":     {"1"},
		"timestamps": {"1"},
		"tail":       {"0"},
	}
	if !since.IsZero() {
		q.Set("since", strconv.FormatFloat(float64(since.UnixNano())/1e9, 'f', 9, 64))
		q.Del("tail")
	}
	resp, err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/logs", q)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Raw container and image documents, so `update` can copy settings it doesn't know about.
type (
	RawContainer struct {
		ID         string                     `json:"Id"`
		Name       string                     `json:"Name"`
		Created    time.Time                  `json:"Created"`
		Image      string                     `json:"Image"` // image id
		Config     map[string]json.RawMessage `json:"Config"`
		HostConfig json.RawMessage            `json:"HostConfig"`
		State      struct {
			Running    bool `json:"Running"`
			Restarting bool `json:"Restarting"`
			ExitCode   int  `json:"ExitCode"`
		} `json:"State"`
	}
	RawImage struct {
		ID     string                     `json:"Id"`
		Config map[string]json.RawMessage `json:"Config"`
	}
)

func (c *Client) call(ctx context.Context, method, path string, q url.Values, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	resp, err := c.do(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) InspectRaw(ctx context.Context, nameOrID string) (RawContainer, error) {
	var r RawContainer
	err := c.call(ctx, http.MethodGet, "/containers/"+url.PathEscape(nameOrID)+"/json", nil, nil, &r)
	return r, err
}

func (c *Client) InspectImage(ctx context.Context, ref string) (RawImage, error) {
	var r RawImage
	err := c.call(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, nil, &r)
	return r, err
}

// Pull downloads ref ("ghcr.io/x/y:latest"). Docker streams progress as JSON lines; an error can arrive mid-stream.
func (c *Client) Pull(ctx context.Context, ref string) error {
	image, tag := splitRef(ref)
	q := url.Values{"fromImage": {image}, "tag": {tag}}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, "/images/create", q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var m struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if m.Error != "" {
			return fmt.Errorf("pull %s: %s", ref, m.Error)
		}
	}
}

// splitRef separates the tag, leaving registry ports ("host:5000/img") alone. Digests are passed whole.
func splitRef(ref string) (string, string) {
	if strings.Contains(ref, "@") {
		return ref, ""
	}
	slash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > slash {
		return ref[:colon], ref[colon+1:]
	}
	return ref, "latest"
}

func (c *Client) Rename(ctx context.Context, id, name string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/rename", url.Values{"name": {name}}, nil, nil)
}

func (c *Client) Stop(ctx context.Context, id string, timeout time.Duration) error {
	err := c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop", url.Values{"t": {strconv.Itoa(int(timeout.Seconds()))}}, nil, nil)
	if err != nil && strings.Contains(err.Error(), "304 Not Modified") {
		return nil // already stopped
	}
	return err
}

func (c *Client) Start(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil, nil)
}

func (c *Client) Remove(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), url.Values{"force": {"true"}}, nil, nil)
}

// Create makes a container from a Config document with HostConfig embedded (the Engine API's create body).
func (c *Client) Create(ctx context.Context, name string, body map[string]any) (string, error) {
	var r struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, &r)
	return r.ID, err
}

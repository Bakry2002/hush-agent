// Package uploader sends batches and heartbeats to the backend as gzip JSON,
// retrying transient failures with exponential backoff.
package uploader

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"
)

const (
	maxRetries = 3
	queueSize  = 20
)

type Uploader struct {
	endpoint  string
	apiKey    string
	userAgent string
	dryRun    bool
	http      *http.Client
	log       *slog.Logger
	queue     chan queued

	mu        sync.Mutex
	lastOK    time.Time
	lastErr   string
	dropped   int
	retryBase time.Duration
	onReply   map[string]func([]byte)
}

// OnReply registers fn to receive the body of each successful response for path
// (the heartbeat reply carries the automatic-update setting). Call before Run.
func (u *Uploader) OnReply(path string, fn func([]byte)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.onReply == nil {
		u.onReply = map[string]func([]byte){}
	}
	u.onReply[path] = fn
}

type queued struct {
	path string
	body any
}

func New(endpoint, apiKey, version string, dryRun bool, log *slog.Logger) *Uploader {
	return &Uploader{
		endpoint:  endpoint,
		apiKey:    apiKey,
		userAgent: "quietlogs-agent/" + version,
		dryRun:    dryRun,
		http:      &http.Client{Timeout: 20 * time.Second},
		log:       log,
		queue:     make(chan queued, queueSize),
		retryBase: time.Second,
	}
}

// Enqueue never blocks. If the backend is down long enough to fill the queue,
// new payloads are dropped and counted.
func (u *Uploader) Enqueue(path string, body any) {
	select {
	case u.queue <- queued{path, body}:
	default:
		u.mu.Lock()
		u.dropped++
		n := u.dropped
		u.mu.Unlock()
		u.log.Warn("upload queue full, dropping payload", "path", path, "droppedTotal", n)
	}
}

// Run sends queued payloads one at a time until ctx is done, then drains what's left.
func (u *Uploader) Run(ctx context.Context) {
	for {
		select {
		case q := <-u.queue:
			u.deliver(ctx, q)
		case <-ctx.Done():
			// Best-effort drain on shutdown, without retries.
			drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			for {
				select {
				case q := <-u.queue:
					_ = u.Send(drainCtx, q.path, q.body)
				default:
					cancel()
					return
				}
			}
		}
	}
}

func (u *Uploader) deliver(ctx context.Context, q queued) {
	delay := u.retryBase
	for attempt := 0; ; attempt++ {
		err := u.Send(ctx, q.path, q.body)
		if err == nil {
			return
		}
		var perm permanentError
		if errors.As(err, &perm) || attempt >= maxRetries || ctx.Err() != nil {
			u.log.Error("upload failed, payload dropped", "path", q.path, "attempts", attempt+1, "err", err)
			return
		}
		u.log.Warn("upload failed, retrying", "path", q.path, "in", delay, "err", err)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return
		}
		delay *= 2
	}
}

type permanentError struct{ error }

// Send posts one payload. 4xx (except 408/429) is permanent; everything else is retryable.
func (u *Uploader) Send(ctx context.Context, path string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return permanentError{err}
	}
	if u.dryRun {
		var pretty bytes.Buffer
		_ = json.Indent(&pretty, raw, "", "  ")
		fmt.Fprintf(os.Stdout, "--- DRY RUN POST %s (%d bytes) ---\n%s\n", path, len(raw), pretty.String())
		u.markOK()
		return nil
	}

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(raw)
	_ = zw.Close()

	gzSize := gz.Len()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.endpoint+path, &gz)
	if err != nil {
		return permanentError{err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("X-API-Key", u.apiKey)
	req.Header.Set("User-Agent", u.userAgent)

	resp, err := u.http.Do(req)
	if err != nil {
		u.markErr(err)
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	switch {
	case resp.StatusCode < 300:
		u.markOK()
		u.mu.Lock()
		fn := u.onReply[path]
		u.mu.Unlock()
		if fn != nil {
			fn(msg)
		}
		u.log.Debug("uploaded", "path", path, "bytes", len(raw), "gzipBytes", gzSize, "status", resp.StatusCode)
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		err = permanentError{fmt.Errorf("%s: API key rejected (check QUIETLOGS_API_KEY): %s", resp.Status, short(msg))}
	case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 && resp.StatusCode != 429:
		err = permanentError{fmt.Errorf("%s: %s", resp.Status, short(msg))}
	default:
		err = fmt.Errorf("%s: %s", resp.Status, short(msg))
	}
	u.markErr(err)
	return err
}

func short(b []byte) []byte {
	b = bytes.TrimSpace(b)
	if len(b) > 512 {
		b = b[:512]
	}
	return b
}

func (u *Uploader) markOK() {
	u.mu.Lock()
	u.lastOK = time.Now()
	u.lastErr = ""
	u.mu.Unlock()
}

func (u *Uploader) markErr(err error) {
	u.mu.Lock()
	u.lastErr = err.Error()
	u.mu.Unlock()
}

type Status struct {
	LastOK  time.Time `json:"lastSuccessfulUpload,omitempty"`
	LastErr string    `json:"lastError,omitempty"`
	Dropped int       `json:"droppedPayloads"`
	Queued  int       `json:"queuedPayloads"`
}

func (u *Uploader) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return Status{LastOK: u.lastOK, LastErr: u.lastErr, Dropped: u.dropped, Queued: len(u.queue)}
}

package uploader

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestSendsGzipJSONWithKey(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "k1" || r.Header.Get("Content-Encoding") != "gzip" || r.URL.Path != "/ingest" {
			t.Errorf("bad request: %s %v", r.URL.Path, r.Header)
		}
		zr, _ := gzip.NewReader(r.Body)
		_ = json.NewDecoder(zr).Decode(&got)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	u := New(srv.URL, "k1", "test", false, quietLog())
	if err := u.Send(context.Background(), "/ingest", map[string]string{"hello": "world"}); err != nil {
		t.Fatal(err)
	}
	if got["hello"] != "world" {
		t.Errorf("body = %v", got)
	}
}

func TestRetriesServerErrorsButNotBadKey(t *testing.T) {
	var calls atomic.Int32
	status := http.StatusServiceUnavailable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(status)
	}))
	defer srv.Close()

	u := New(srv.URL, "k", "test", false, quietLog())
	u.retryBase = time.Millisecond
	u.deliver(context.Background(), queued{"/ingest", map[string]int{"a": 1}})
	if n := calls.Load(); n != maxRetries+1 {
		t.Errorf("503: want %d attempts, got %d", maxRetries+1, n)
	}

	calls.Store(0)
	status = http.StatusUnauthorized
	u.deliver(context.Background(), queued{"/ingest", map[string]int{"a": 1}})
	if n := calls.Load(); n != 1 {
		t.Errorf("401: want 1 attempt, got %d", n)
	}
	if u.Status().LastErr == "" {
		t.Error("last error not recorded")
	}
}

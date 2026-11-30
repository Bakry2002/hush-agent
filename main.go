// Command quietlogs-agent watches Docker container logs, keeps only errors,
// redacts secrets, groups repeats and sends them to the Hush backend. (The container keeps its original
// name, quietlogs-agent, so existing installs and updates keep working.)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bakry2002/hush-agent/internal/batch"
	"github.com/bakry2002/hush-agent/internal/config"
	"github.com/bakry2002/hush-agent/internal/docker"
	"github.com/bakry2002/hush-agent/internal/fingerprint"
	"github.com/bakry2002/hush-agent/internal/pipeline"
	"github.com/bakry2002/hush-agent/internal/redact"
	"github.com/bakry2002/hush-agent/internal/selfstats"
	"github.com/bakry2002/hush-agent/internal/selfupdate"
	"github.com/bakry2002/hush-agent/internal/updater"
	"github.com/bakry2002/hush-agent/internal/uploader"
	"github.com/bakry2002/hush-agent/internal/watcher"
)

// version is set at build time: -ldflags "-X main.version=0.1.0"
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "health":
			os.Exit(healthcheck())
		case "version", "--version", "-v":
			fmt.Println(version)
			return
		case "update":
			os.Exit(update(os.Args[2:]))
		}
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "hush agent:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	matcher, err := pipeline.NewMatcher(cfg.Keywords, cfg.Exclude)
	if err != nil {
		return err
	}
	redactor, err := redact.New(cfg.Redact)
	if err != nil {
		return err
	}
	dc, err := docker.New(cfg.DockerHost)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverName := cfg.ServerName
	if info, err := dc.Info(ctx); err != nil {
		log.Error("cannot reach Docker; will keep retrying", "dockerHost", cfg.DockerHost, "err", err,
			"hint", "mount the socket: -v /var/run/docker.sock:/var/run/docker.sock:ro")
	} else {
		if serverName == "" {
			serverName = info.Name
		}
		log.Info("connected to Docker", "server", info.Name, "dockerVersion", info.ServerVersion, "defaultLogDriver", info.LoggingDriver)
	}
	if serverName == "" {
		serverName, _ = os.Hostname()
	}

	up := uploader.New(cfg.Endpoint, cfg.APIKey, version, cfg.DryRun, log)

	// Automatic updates: only acted on when the user turned them on for this server, never with QUIETLOGS_AUTO_UPDATE=false.
	updates := selfupdate.New(dc, version, cfg.DockerHost, selfupdate.Hostname(), cfg.AutoUpdateOff, log)
	updates.Init(ctx) // each Docker call has its own timeout; ctx also stops the follow-up check
	up.OnReply("/heartbeat", func(body []byte) { updates.OnHeartbeatReply(ctx, body) })
	upCtx, upCancel := context.WithCancel(context.Background())
	upDone := make(chan struct{})
	go func() { up.Run(upCtx); close(upDone) }()

	batcher := batch.New(cfg.BatchSize, cfg.BatchInterval, func(entries []batch.Entry, events []batch.Event, changes []batch.Change) {
		log.Info("flushing batch", "entries", len(entries), "events", len(events), "changes", len(changes))
		up.Enqueue("/ingest", batch.Batch{
			ServerName:   serverName,
			AgentVersion: version,
			SentAt:       time.Now().UTC(),
			Entries:      nonNil(entries),
			Events:       nonNil(events),
			Changes:      changes,
		})
	})

	grouper := pipeline.NewGrouper(matcher, func(g pipeline.Group) {
		lines := redactor.Lines(g.Lines)
		sig := redactor.Line(g.Signature())
		if cfg.MetadataOnly {
			lines = []string{pipeline.MetadataLine(lines)} // the fingerprint below is a one-way hash
		}
		log.Debug("error captured", "container", g.Container, "line", lines[0])
		batcher.Add(batch.Entry{
			Container:   g.Container,
			ContainerID: g.ContainerID,
			Stream:      g.Stream,
			Fingerprint: fingerprint.Of(g.Container, sig),
			Count:       1,
			FirstSeen:   g.Time,
			LastSeen:    g.Time,
			Lines:       lines,
		})
	})

	lines := make(chan pipeline.Input, 2048)
	w := watcher.New(dc, cfg.Containers, lines, batcher.AddEvent, batcher.AddChange, log)

	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); w.Run(ctx) }()
	go func() { defer wg.Done(); process(ctx, lines, grouper) }()
	go func() { defer wg.Done(); batcher.Run(ctx) }()
	go func() {
		defer wg.Done()
		heartbeat(ctx, cfg.HeartbeatEvery, serverName, w, up, updates, cfg.MetadataOnly, log)
	}()
	go serveHealth(ctx, cfg.HealthAddr, w, up, log)

	log.Info("hush agent started", "version", version, "server", serverName, "endpoint", cfg.Endpoint,
		"dryRun", cfg.DryRun, "metadataOnly", cfg.MetadataOnly, "batchSize", cfg.BatchSize, "batchInterval", cfg.BatchInterval)

	<-ctx.Done()
	log.Info("shutting down")
	wg.Wait()
	batcher.Flush() // anything the grouper closed during shutdown
	upCancel()
	select {
	case <-upDone:
	case <-time.After(10 * time.Second):
	}
	return nil
}

// process is the only goroutine that touches the grouper.
func process(ctx context.Context, in <-chan pipeline.Input, g *pipeline.Grouper) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case l := <-in:
			g.Add(l)
		case <-tick.C:
			g.Tick()
		case <-ctx.Done():
			// drain what's buffered, then close open stack traces
			for {
				select {
				case l := <-in:
					g.Add(l)
				default:
					g.Flush()
					return
				}
			}
		}
	}
}

type heartbeatContainer struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Image string `json:"image"`
	State string `json:"state"`
}

type heartbeatPayload struct {
	ServerName   string               `json:"serverName"`
	AgentVersion string               `json:"agentVersion"`
	SentAt       time.Time            `json:"sentAt"`
	Containers   []heartbeatContainer `json:"containers"`
	Stats        *selfstats.Stats     `json:"stats,omitempty"`
	SelfUpdate   *selfupdate.Status   `json:"selfUpdate,omitempty"`
	Privacy      privacyInfo          `json:"privacy"`
}

type privacyInfo struct {
	MetadataOnly bool `json:"metadataOnly"`
}

func heartbeat(ctx context.Context, every time.Duration, serverName string, w *watcher.Watcher, up *uploader.Uploader, updates *selfupdate.Manager, metadataOnly bool, log *slog.Logger) {
	send := func() {
		cs, err := w.Running(ctx)
		if err != nil {
			log.Warn("heartbeat: cannot list containers", "err", err)
		}
		list := make([]heartbeatContainer, 0, len(cs))
		for _, c := range cs {
			list = append(list, heartbeatContainer{Name: c.Name(), ID: docker.ShortID(c.ID), Image: c.Image, State: c.State})
		}
		stats, err := selfstats.Read()
		if err != nil {
			log.Debug("heartbeat: no self stats", "err", err)
		}
		su := updates.Status()
		up.Enqueue("/heartbeat", heartbeatPayload{ServerName: serverName, AgentVersion: version, SentAt: time.Now().UTC(), Containers: list, Stats: stats, SelfUpdate: &su, Privacy: privacyInfo{MetadataOnly: metadataOnly}})
	}
	send()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			send()
		case <-ctx.Done():
			return
		}
	}
}

func serveHealth(ctx context.Context, addr string, w *watcher.Watcher, up *uploader.Uploader, log *slog.Logger) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"status":   "ok",
			"version":  version,
			"watching": w.Watching(),
			"upload":   up.Status(),
		})
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Warn("health endpoint disabled", "addr", addr, "err", err)
	}
}

// healthcheck is used by Docker's HEALTHCHECK (the scratch image has no curl).
func healthcheck() int {
	addr := os.Getenv("QUIETLOGS_HEALTH_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, "unhealthy:", err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "unhealthy:", resp.Status)
		return 1
	}
	return 0
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// update replaces the running agent container with one on the newest image, same settings.
// Run it from the new image with the socket mounted read-write:
//
//	docker run --rm --pull always -v /var/run/docker.sock:/var/run/docker.sock ghcr.io/bakry2002/quietlogs-agent update
func update(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	name := fs.String("name", "quietlogs-agent", "name of the agent container to update")
	image := fs.String("image", "", "image to update to (default: the current image's :latest)")
	force := fs.Bool("force", false, "recreate the container even if it already runs the newest image")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dc, err := docker.New(envOr("DOCKER_HOST", "unix:///var/run/docker.sock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "hush agent update:", err)
		return 1
	}
	self, _ := os.Hostname()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Printf("Hush agent updater %s\n", version)
	if _, err := updater.Run(ctx, dc, updater.Options{Name: *name, Image: *image, Force: *force, Self: self}, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "Update failed:", err)
		if strings.Contains(err.Error(), "permission denied") || strings.Contains(err.Error(), "read-only") {
			fmt.Fprintln(os.Stderr, "Mount the Docker socket without :ro for the update: -v /var/run/docker.sock:/var/run/docker.sock")
		}
		return 1
	}
	return 0
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

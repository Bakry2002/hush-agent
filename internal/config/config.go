// Package config reads the agent's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultKeywords are matched as whole words, case-insensitive.
// Words ending in "Error"/"Exception" (TypeError, NullPointerException) are matched separately.
var DefaultKeywords = []string{"error", "critical", "fatal", "panic", "traceback", "exception"}

type Config struct {
	APIKey         string
	Endpoint       string // base URL; /ingest and /heartbeat are appended
	ServerName     string // empty = use the Docker host's name
	Keywords       []string
	Exclude        string // optional regex; matching lines are dropped
	Redact         string // optional extra regex to redact
	Containers     []string
	BatchSize      int
	BatchInterval  time.Duration
	HeartbeatEvery time.Duration
	HealthAddr     string
	DockerHost     string
	DryRun         bool
	Debug          bool
	// AutoUpdateOff locks automatic updates off on this server (QUIETLOGS_AUTO_UPDATE=false),
	// whatever the dashboard says. Unset: follow the per-server switch in the dashboard (off by default).
	AutoUpdateOff bool
	// MetadataOnly (QUIETLOGS_SEND=metadata): no log text leaves the server, only the error type,
	// counts, container names and events.
	MetadataOnly bool
}

func Load() (Config, error) {
	c := Config{
		APIKey:         os.Getenv("QUIETLOGS_API_KEY"),
		Endpoint:       strings.TrimRight(env("QUIETLOGS_ENDPOINT", "https://blissful-cod-10.convex.site"), "/"),
		ServerName:     os.Getenv("QUIETLOGS_SERVER_NAME"),
		Keywords:       list(os.Getenv("QUIETLOGS_FILTER")),
		Exclude:        os.Getenv("QUIETLOGS_EXCLUDE"),
		Redact:         os.Getenv("QUIETLOGS_REDACT"),
		Containers:     list(os.Getenv("QUIETLOGS_CONTAINERS")),
		HealthAddr:     env("QUIETLOGS_HEALTH_ADDR", "127.0.0.1:8080"),
		DockerHost:     env("DOCKER_HOST", "unix:///var/run/docker.sock"),
		DryRun:         boolEnv("QUIETLOGS_DRY_RUN"),
		Debug:          boolEnv("QUIETLOGS_DEBUG"),
		AutoUpdateOff:  falseEnv("QUIETLOGS_AUTO_UPDATE"),
		HeartbeatEvery: 60 * time.Second,
	}
	if len(c.Keywords) == 0 {
		c.Keywords = DefaultKeywords
	}

	var err error
	if c.BatchSize, err = intEnv("QUIETLOGS_BATCH_SIZE", 50); err != nil {
		return c, err
	}
	if c.BatchInterval, err = durationEnv("QUIETLOGS_BATCH_INTERVAL", 10*time.Second); err != nil {
		return c, err
	}
	if c.APIKey == "" && !c.DryRun {
		return c, errors.New("QUIETLOGS_API_KEY is required (or set QUIETLOGS_DRY_RUN=true to print batches instead of sending them)")
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("QUIETLOGS_SEND"))) {
	case "", "errors", "full":
	case "metadata":
		c.MetadataOnly = true
	default:
		return c, errors.New("QUIETLOGS_SEND must be \"errors\" (default) or \"metadata\"")
	}
	if c.BatchSize < 1 {
		return c, errors.New("QUIETLOGS_BATCH_SIZE must be at least 1")
	}
	if c.BatchInterval < time.Second {
		return c, errors.New("QUIETLOGS_BATCH_INTERVAL must be at least 1s")
	}
	return c, nil
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func list(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func boolEnv(key string) bool {
	b, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv(key)))
	return b
}

// falseEnv is true only when key is set to a false value ("false", "0", "off", "no").
func falseEnv(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "false", "0", "off", "no":
		return true
	}
	return false
}

func intEnv(key string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return n, nil
}

func durationEnv(key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return d, nil
}

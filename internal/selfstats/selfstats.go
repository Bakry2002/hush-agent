// Package selfstats reports the agent's own resource use (memory, CPU) from /proc,
// so the dashboard can show what the agent costs on the server it watches.
package selfstats

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Stats is sent with each heartbeat. CPU is cumulative; the backend turns two samples into a percentage.
type Stats struct {
	RSSBytes      int64   `json:"rssBytes"`
	CPUSeconds    float64 `json:"cpuSeconds"`
	Goroutines    int     `json:"goroutines"`
	UptimeSeconds int64   `json:"uptimeSeconds"`
}

// clockTicks is USER_HZ, 100 on every Linux build the agent targets (amd64, arm64).
const clockTicks = 100

var start = time.Now()

// Read returns the current stats, or an error where /proc is unavailable (non-Linux dev machines).
func Read() (*Stats, error) {
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return nil, err
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return nil, err
	}
	rss, err := ParseRSS(string(status))
	if err != nil {
		return nil, err
	}
	cpu, err := ParseCPUSeconds(string(stat))
	if err != nil {
		return nil, err
	}
	return &Stats{
		RSSBytes:      rss,
		CPUSeconds:    cpu,
		Goroutines:    runtime.NumGoroutine(),
		UptimeSeconds: int64(time.Since(start).Seconds()),
	}, nil
}

// ParseRSS reads "VmRSS:   6144 kB" from /proc/self/status.
func ParseRSS(status string) (int64, error) {
	for _, line := range strings.Split(status, "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		f := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
		if len(f) < 1 {
			break
		}
		kb, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || kb < 0 {
			return 0, errors.New("bad VmRSS value")
		}
		return kb * 1024, nil
	}
	return 0, errors.New("VmRSS not found")
}

// ParseCPUSeconds sums utime and stime (fields 14 and 15) from /proc/self/stat.
// The command name (field 2) is in parentheses and may contain spaces, so parse after the last ')'.
func ParseCPUSeconds(stat string) (float64, error) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, errors.New("bad /proc/self/stat")
	}
	f := strings.Fields(stat[i+1:])
	// f[0] is field 3 (state), so field 14 is f[11] and field 15 is f[12].
	if len(f) < 13 {
		return 0, errors.New("short /proc/self/stat")
	}
	u, err1 := strconv.ParseUint(f[11], 10, 64)
	s, err2 := strconv.ParseUint(f[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, errors.New("bad cpu fields")
	}
	return float64(u+s) / clockTicks, nil
}

// Command mockserver is a stand-in for the Convex backend during agent development.
// It accepts /ingest and /heartbeat, checks the API key header, and prints what arrived.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	addr := ":9090"
	if v := os.Getenv("MOCK_ADDR"); v != "" {
		addr = v
	}
	wantKey := os.Getenv("MOCK_API_KEY") // empty = accept any non-empty key

	http.HandleFunc("/ingest", handler("INGEST", wantKey, printIngest))
	http.HandleFunc("/heartbeat", handler("HEARTBEAT", wantKey, printHeartbeat))
	log.Printf("mockserver listening on %s (POST /ingest, POST /heartbeat)", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}

func handler(name, wantKey string, print func(map[string]any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		key := r.Header.Get("X-API-Key")
		if key == "" || (wantKey != "" && key != wantKey) {
			log.Printf("%s rejected: bad API key %q", name, key)
			http.Error(w, "invalid API key", http.StatusUnauthorized)
			return
		}
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, "bad gzip", http.StatusBadRequest)
				return
			}
			defer zr.Close()
			body = zr
		}
		raw, err := io.ReadAll(io.LimitReader(body, 5<<20))
		if err != nil {
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		fmt.Printf("\n=== %s %s from %v (agent %v, %d bytes) ===\n",
			time.Now().Format("15:04:05"), name, payload["serverName"], payload["agentVersion"], len(raw))
		print(payload)
		if os.Getenv("MOCK_VERBOSE") == "true" {
			var pretty bytes.Buffer
			_ = json.Indent(&pretty, raw, "", "  ")
			fmt.Println(pretty.String())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		reply := map[string]any{"status": "accepted"}
		if name == "HEARTBEAT" {
			// MOCK_AUTO_UPDATE=true and MOCK_LATEST_VERSION=x.y.z try out automatic updates locally.
			reply["autoUpdate"] = os.Getenv("MOCK_AUTO_UPDATE") == "true"
			reply["latestAgentVersion"] = os.Getenv("MOCK_LATEST_VERSION")
		}
		_ = json.NewEncoder(w).Encode(reply)
	}
}

func printSelfUpdate(p map[string]any) {
	if su, ok := p["selfUpdate"]; ok {
		fmt.Printf("  selfUpdate: %v\n", su)
	}
}

func printIngest(p map[string]any) {
	entries, _ := p["entries"].([]any)
	for _, e := range entries {
		m, _ := e.(map[string]any)
		lines, _ := m["lines"].([]any)
		fmt.Printf("  [%v] x%v  fp=%v  (%d lines)\n", m["container"], m["count"], m["fingerprint"], len(lines))
		for i, l := range lines {
			if i == 6 {
				fmt.Printf("      ... %d more\n", len(lines)-6)
				break
			}
			fmt.Printf("      | %v\n", l)
		}
	}
	events, _ := p["events"].([]any)
	for _, e := range events {
		m, _ := e.(map[string]any)
		extra := ""
		if c, ok := m["exitCode"]; ok {
			extra = fmt.Sprintf(" exitCode=%v", c)
		}
		fmt.Printf("  EVENT [%v] %v%s\n", m["container"], strings.ToUpper(fmt.Sprint(m["action"])), extra)
	}
}

func printHeartbeat(p map[string]any) {
	printSelfUpdate(p)
	cs, _ := p["containers"].([]any)
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		m, _ := c.(map[string]any)
		names = append(names, fmt.Sprint(m["name"]))
	}
	fmt.Printf("  containers: %s\n", strings.Join(names, ", "))
}

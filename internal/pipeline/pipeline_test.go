package pipeline

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bakry2002/hush-agent/internal/config"
	"github.com/bakry2002/hush-agent/internal/fingerprint"
)

func newMatcher(t *testing.T) *Matcher {
	t.Helper()
	m, err := NewMatcher(config.DefaultKeywords, "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMatcher(t *testing.T) {
	m := newMatcher(t)
	yes := []string{
		"ERROR: could not connect to server",
		`{"level":"error","msg":"boom"}`,
		"level=error msg=boom",
		"FATAL: password authentication failed",
		"panic: runtime error: index out of range",
		"Traceback (most recent call last):",
		"java.lang.NullPointerException: x is null",
		"TypeError: Cannot read properties of undefined",
		"[CRITICAL] disk full",
		`{"level":"error","msg":"query failed"}`,
		`severity: FATAL db down`,
		`ERROR: duplicate key value violates unique constraint "users_pkey"`,
		`2026/11/18 08:54:53 [error] 2568#0: *33394 upstream timed out (110: Connection timed out) while reading response header from upstream, client: 172.19.0.1`,
		`request failed with error.`,
	}
	no := []string{
		"GET /health 200 4ms",
		"Completed with 0 errors",
		"no errors found",
		"errors=0 warnings=2",
		"user clicked errorPage link", // not a whole word
		`level=info msg="retrying after error"`,
		`                    'error',`, // a SQL string literal (real false positive)
		`jsonb_build_object('error', $4::text, 'errorCode', $3::text))`,
		`status IN ('error', 'failed')`,
		`2026/11/18 08:55:06 [info] 2568#0: *33415 [lua] ipmatcher.lua:311: match(): request: "GET /app/components/error-fallback.tsx HTTP/1.1"`,
		`172.19.0.1 - - [18/Nov/2026:08:55:06 +0000] "GET /app/components/error-fallback.tsx?t=1 HTTP/1.1" 200 10265 "-" "Mozilla/5.0"`,
		`GET /api/error/report 200`,
		// Access-log lines never count, whatever the status: the app logs the real error next to them.
		`10.0.0.1 - - [18/Nov/2026:08:55:06 +0000] "GET /api HTTP/1.1" 502 0 "-" "curl" error`,
		`INFO:     172.18.0.7:57268 - "POST /orders HTTP/1.1" 500 Internal Server Error`,
		`calling on_error handler`,
	}
	for _, s := range yes {
		if !m.Match(s) {
			t.Errorf("should match: %q", s)
		}
	}
	for _, s := range no {
		if m.Match(s) {
			t.Errorf("should not match: %q", s)
		}
	}
}

func TestExclude(t *testing.T) {
	m, err := NewMatcher(config.DefaultKeywords, `healthcheck`)
	if err != nil {
		t.Fatal(err)
	}
	if m.Match("ERROR healthcheck timed out") {
		t.Error("excluded line matched")
	}
}

func collect(t *testing.T, lines ...string) []Group {
	t.Helper()
	var out []Group
	g := NewGrouper(newMatcher(t), func(gr Group) { out = append(out, gr) })
	for _, l := range lines {
		g.Add(Input{Container: "app", ContainerID: "c1", Stream: "stderr", Time: time.Now(), Text: l})
	}
	g.Flush()
	return out
}

func TestPythonTraceback(t *testing.T) {
	gs := collect(t,
		"INFO starting",
		"Traceback (most recent call last):",
		`  File "/app/main.py", line 10, in <module>`,
		"    main()",
		`  File "/app/main.py", line 6, in main`,
		"    raise ValueError(\"bad input\")",
		"ValueError: bad input",
		"INFO next request",
	)
	if len(gs) != 1 {
		t.Fatalf("want 1 group, got %d: %+v", len(gs), gs)
	}
	if len(gs[0].Lines) != 6 {
		t.Errorf("want 6 lines, got %d: %q", len(gs[0].Lines), gs[0].Lines)
	}
	if gs[0].Signature() != "ValueError: bad input" {
		t.Errorf("signature = %q", gs[0].Signature())
	}
}

func TestChainedPythonTraceback(t *testing.T) {
	gs := collect(t,
		"Traceback (most recent call last):",
		`  File "a.py", line 1, in f`,
		"KeyError: 'x'",
		"",
		"During handling of the above exception, another exception occurred:",
		"",
		"Traceback (most recent call last):",
		`  File "a.py", line 3, in g`,
		"RuntimeError: wrapped",
	)
	// The first exception line closes the group; the chained part becomes a second group.
	if len(gs) != 2 || gs[1].Signature() != "RuntimeError: wrapped" {
		t.Fatalf("got %+v", gs)
	}
}

func TestJavaAndNodeStacks(t *testing.T) {
	gs := collect(t,
		"Exception in thread \"main\" java.lang.IllegalStateException: closed",
		"\tat com.acme.Db.query(Db.java:42)",
		"\tat com.acme.Main.main(Main.java:7)",
		"Caused by: java.io.IOException: broken pipe",
		"\t... 2 more",
		"Error: ECONNREFUSED 127.0.0.1:6379",
		"    at TCPConnectWrap.afterConnect (node:net:1555:16)",
		"normal line",
	)
	if len(gs) != 2 {
		t.Fatalf("want 2 groups, got %d: %+v", len(gs), gs)
	}
	if len(gs[0].Lines) != 5 || len(gs[1].Lines) != 2 {
		t.Errorf("line counts %d, %d", len(gs[0].Lines), len(gs[1].Lines))
	}
}

func TestGoPanic(t *testing.T) {
	gs := collect(t,
		"panic: runtime error: invalid memory address or nil pointer dereference",
		"[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x45]",
		"",
		"goroutine 1 [running]:",
		"main.main()",
		"\t/app/main.go:12 +0x1d",
		"exit status 2",
	)
	if len(gs) != 1 || len(gs[0].Lines) != 6 {
		t.Fatalf("got %+v", gs)
	}
}

func TestGroupCapAndIdleClose(t *testing.T) {
	var out []Group
	g := NewGrouper(newMatcher(t), func(gr Group) { out = append(out, gr) })
	now := time.Now()
	g.now = func() time.Time { return now }
	g.Add(Input{ContainerID: "c1", Text: "Error: x"})
	for i := 0; i < 100; i++ {
		g.Add(Input{ContainerID: "c1", Text: "    at frame " + strings.Repeat("y", i%3)})
	}
	g.Tick()
	if len(out) != 0 {
		t.Fatal("closed too early")
	}
	now = now.Add(IdleClose + time.Millisecond)
	g.Tick()
	if len(out) != 1 || len(out[0].Lines) != MaxGroupLines {
		t.Fatalf("got %d groups, %d lines", len(out), len(out[0].Lines))
	}
	lines := out[0].Lines
	if lines[0] != "Error: x" || lines[HeadLines] != "    ... 72 lines omitted ..." {
		t.Errorf("head/marker wrong: %q / %q", lines[0], lines[HeadLines])
	}
	if lines[len(lines)-1] != "    at frame "+strings.Repeat("y", 99%3) {
		t.Errorf("tail must end with the last line seen, got %q", lines[len(lines)-1])
	}
}

func TestContainersDoNotMix(t *testing.T) {
	var out []Group
	g := NewGrouper(newMatcher(t), func(gr Group) { out = append(out, gr) })
	g.Add(Input{ContainerID: "a", Text: "Error: in a"})
	g.Add(Input{ContainerID: "b", Text: "    at b-frame"}) // continuation-looking line from another container
	g.Add(Input{ContainerID: "a", Text: "    at a-frame"})
	g.Flush()
	if len(out) != 1 || len(out[0].Lines) != 2 || out[0].Lines[1] != "    at a-frame" {
		t.Fatalf("got %+v", out)
	}
}

// readLines loads a real log capture (from the QuietLogs test lab) from testdata.
func readLines(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// Found in the beta: uvicorn's traceback is ~70 lines and the cause is on the last one.
// It used to be cut at 30 lines, and its header became a separate incident.
func TestLongUvicornTracebackIsOneGroupAndKeepsTheCause(t *testing.T) {
	trace := readLines(t, "uvicorn_asgi_trace.txt")
	if len(trace) < 60 {
		t.Fatalf("fixture too short: %d lines", len(trace))
	}
	in := append([]string{"INFO:     172.18.0.7:57266 - \"GET /orders/12 HTTP/1.1\" 200 OK"}, trace...)
	in = append(in, `INFO:     172.18.0.7:57268 - "POST /orders HTTP/1.1" 500 Internal Server Error`, "INFO next request")
	gs := collect(t, in...)
	if len(gs) != 1 {
		t.Fatalf("want 1 group (header + traceback, access line ignored), got %d: %q", len(gs), sigs(gs))
	}
	g := gs[0]
	if len(g.Lines) != MaxGroupLines {
		t.Errorf("want %d lines, got %d", MaxGroupLines, len(g.Lines))
	}
	if g.Lines[0] != "ERROR:    Exception in ASGI application" || !strings.Contains(g.Lines[HeadLines], "lines omitted") {
		t.Errorf("head/marker wrong: %q", g.Lines[:HeadLines+1])
	}
	if last := g.Lines[len(g.Lines)-1]; last != "ZeroDivisionError: float division by zero" {
		t.Errorf("the cause must survive, last line = %q", last)
	}
	if !strings.Contains(strings.Join(g.Lines, "\n"), "unit_price = o.amount / o.qty") {
		t.Error("the app's own frame near the bottom must survive")
	}
	if got := g.Signature(); got != "ERROR:    Exception in ASGI application :: ZeroDivisionError: float division by zero" {
		t.Errorf("signature = %q", got)
	}
}

func TestSameHeaderDifferentCauseAreDifferentIncidents(t *testing.T) {
	trace := readLines(t, "uvicorn_asgi_trace.txt")
	other := append(append([]string{}, trace[:len(trace)-1]...), `psycopg.OperationalError: connection failed: connection to server at "172.18.0.2", port 5432 failed: FATAL:  sorry, too many clients already`)
	a := collect(t, append(trace, "INFO x")...)
	b := collect(t, append(other, "INFO x")...)
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("groups: %d, %d", len(a), len(b))
	}
	if fingerprint.Of("api", a[0].Signature()) == fingerprint.Of("api", b[0].Signature()) {
		t.Error("a ZeroDivisionError and a DB connection error must not share an incident")
	}
}

func TestLoggedExceptionHeaderJoinsItsTraceback(t *testing.T) {
	block := func(ts, order string) []string {
		return []string{
			ts + " ERROR orders: payment failed for order " + order,
			"Traceback (most recent call last):",
			`  File "/app/api.py", line 90, in checkout`,
			"    res.raise_for_status()",
			`  File "/usr/local/lib/python3.12/site-packages/httpx/_models.py", line 829, in raise_for_status`,
			"    raise HTTPStatusError(message, request=request, response=self)",
			"httpx.HTTPStatusError: Server error '503 Service Unavailable' for url 'http://payments:9000/charge'",
			"For more information check: https://developer.mozilla.org/en-US/docs/Web/HTTP/Status/503",
			`INFO:     172.18.0.7:37336 - "POST /checkout/1 HTTP/1.1" 502 Bad Gateway`,
		}
	}
	gs := collect(t, append(block("2026-11-19 09:21:58,518", "469"), block("2026-11-19 09:22:03,101", "12")...)...)
	if len(gs) != 2 {
		t.Fatalf("want 2 groups (one per occurrence), got %d: %q", len(gs), sigs(gs))
	}
	if len(gs[0].Lines) != 7 || !strings.HasPrefix(gs[0].Lines[1], "Traceback") {
		t.Errorf("header and traceback must be one group: %q", gs[0].Lines)
	}
	if fingerprint.Of("api", gs[0].Signature()) != fingerprint.Of("api", gs[1].Signature()) {
		t.Errorf("same error, different order id and time, must be one incident:\n%q\n%q", gs[0].Signature(), gs[1].Signature())
	}
}

func TestHeaderWithoutTracebackStaysAlone(t *testing.T) {
	gs := collect(t, "ERROR orders: payment failed", "INFO next", "Traceback (most recent call last):", `  File "a.py", line 1`, "KeyError: 'x'")
	if len(gs) != 2 || gs[0].Signature() != "ERROR orders: payment failed" || gs[1].Signature() != "KeyError: 'x'" {
		t.Fatalf("got %q", sigs(gs))
	}
}

func sigs(gs []Group) []string {
	out := make([]string, len(gs))
	for i, g := range gs {
		out[i] = g.Signature()
	}
	return out
}

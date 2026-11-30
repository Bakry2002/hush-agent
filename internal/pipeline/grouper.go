package pipeline

import (
	"fmt"
	"strings"
	"time"
)

const (
	// MaxGroupLines caps one stack trace sample: the first HeadLines, a marker line, and the last TailLines.
	// Keeping the end matters: Python, Java and Node put the actual exception (the cause) at the bottom.
	MaxGroupLines = 30
	HeadLines     = 10
	TailLines     = MaxGroupLines - HeadLines - 1
	// IdleClose closes a group when no continuation line arrives for this long.
	IdleClose = 2 * time.Second
)

// Input is one log line from one container.
type Input struct {
	Container   string
	ContainerID string
	Stream      string
	Time        time.Time
	Text        string
}

// Group is one error occurrence: the matched line plus its stack trace.
type Group struct {
	Container   string
	ContainerID string
	Stream      string
	Time        time.Time
	Lines       []string
}

// Signature is what identifies the error for fingerprinting.
//   - A bare Python traceback starts with "Traceback (most recent call last):", so its last line
//     (the exception) identifies it.
//   - A logged exception ("ERROR payment failed for order 469" + traceback) is identified by both:
//     the header says where it was logged, the exception says what went wrong. A generic header such as
//     "Exception in ASGI application" then still separates a ZeroDivisionError from a KeyError.
func (g Group) Signature() string {
	if len(g.Lines) < 2 || !hasTraceback(g.Lines) {
		return g.Lines[0]
	}
	last := g.Lines[len(g.Lines)-1]
	if isTracebackStart(g.Lines[0]) {
		return last
	}
	return g.Lines[0] + " :: " + last
}

func isTracebackStart(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "Traceback (most recent call last)")
}

func hasTraceback(lines []string) bool {
	for _, l := range lines {
		if isTracebackStart(l) {
			return true
		}
	}
	return false
}

type open struct {
	g       Group // g.Lines holds the head (first HeadLines lines)
	tail    []string
	total   int  // lines seen, including ones dropped from the middle
	python  bool // Python traceback: ends at the first unindented exception line
	goPanic bool // Go panic: the process is dying, everything after it is the trace
	lastAt  time.Time
}

// add keeps the first HeadLines lines and the last TailLines, so a long trace keeps both its
// entry point and the exception at the bottom.
func (o *open) add(text string) {
	o.total++
	if len(o.g.Lines) < HeadLines {
		o.g.Lines = append(o.g.Lines, text)
		return
	}
	o.tail = append(o.tail, text)
	if len(o.tail) > TailLines {
		o.tail = o.tail[1:]
	}
}

func (o *open) lines() []string {
	omitted := o.total - len(o.g.Lines) - len(o.tail)
	out := make([]string, 0, len(o.g.Lines)+len(o.tail)+1)
	out = append(out, o.g.Lines...)
	if omitted > 0 {
		out = append(out, fmt.Sprintf("    ... %d lines omitted ...", omitted))
	}
	return append(out, o.tail...)
}

// Grouper is not safe for concurrent use; feed it from a single goroutine.
type Grouper struct {
	m    *Matcher
	open map[string]*open // by container id
	emit func(Group)
	now  func() time.Time
}

func NewGrouper(m *Matcher, emit func(Group)) *Grouper {
	return &Grouper{m: m, open: map[string]*open{}, emit: emit, now: time.Now}
}

func (gr *Grouper) Add(in Input) {
	if cur := gr.open[in.ContainerID]; cur != nil {
		// "ERROR something failed" followed by a traceback is one error (Python logging.exception,
		// uvicorn's "Exception in ASGI application"): keep the header and switch to traceback mode.
		if !cur.python && !cur.goPanic && cur.total == 1 && isTracebackStart(in.Text) {
			cur.add(in.Text)
			cur.python = true
			cur.lastAt = gr.now()
			return
		}
		if gr.continues(cur, in.Text) {
			return
		}
		gr.close(in.ContainerID)
	}
	if !gr.m.Match(in.Text) {
		return
	}
	gr.open[in.ContainerID] = &open{
		g: Group{
			Container:   in.Container,
			ContainerID: in.ContainerID,
			Stream:      in.Stream,
			Time:        in.Time,
			Lines:       []string{in.Text},
		},
		total:   1,
		python:  strings.Contains(in.Text, "Traceback (most recent call last)"),
		goPanic: strings.HasPrefix(in.Text, "panic: ") || strings.HasPrefix(in.Text, "fatal error: "),
		lastAt:  gr.now(),
	}
}

// continues appends the line to the open group if it is part of it.
func (gr *Grouper) continues(cur *open, text string) bool {
	if (cur.python || cur.goPanic) && strings.TrimSpace(text) == "" {
		cur.lastAt = gr.now()
		return true // blank lines inside chained Python exceptions and Go panics
	}
	if !cur.goPanic && !isContinuation(text, cur.python) {
		return false
	}
	cur.add(text)
	cur.lastAt = gr.now()

	// An unindented line inside a Python traceback is either a chaining
	// sentence, a new "Traceback", or the final exception line that closes it.
	if cur.python && text[0] != ' ' && text[0] != '\t' {
		t := strings.TrimSpace(text)
		if !strings.HasPrefix(t, "Traceback") &&
			!strings.HasPrefix(t, "During handling") &&
			!strings.HasPrefix(t, "The above exception") {
			gr.close(cur.g.ContainerID)
		}
	}
	return true
}

func (gr *Grouper) close(containerID string) {
	if cur := gr.open[containerID]; cur != nil {
		delete(gr.open, containerID)
		g := cur.g
		g.Lines = cur.lines()
		gr.emit(g)
	}
}

// Tick closes groups that have been idle for IdleClose. Call it about once a second.
func (gr *Grouper) Tick() {
	cutoff := gr.now().Add(-IdleClose)
	for id, cur := range gr.open {
		if cur.lastAt.Before(cutoff) {
			gr.close(id)
		}
	}
}

// Flush closes every open group (on shutdown).
func (gr *Grouper) Flush() {
	for id := range gr.open {
		gr.close(id)
	}
}

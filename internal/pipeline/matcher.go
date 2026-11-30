// Package pipeline decides which log lines are errors and groups multi-line stack traces.
package pipeline

import (
	"fmt"
	"regexp"
	"strings"
)

type Matcher struct {
	keywords *regexp.Regexp
	suffix   *regexp.Regexp // TypeError, NullPointerException, ...
	quoted   *regexp.Regexp // 'error' / "error" used as a value, e.g. in a logged SQL query
	exclude  *regexp.Regexp
}

// levelField finds structured log levels (level=error, "level":"error", severity: FATAL)
// so they still count after quoted keywords are removed.
var levelField = regexp.MustCompile(`(?i)"?\b(?:level|severity|lvl|loglevel)"?\s*[:=]\s*"?(error|err|critical|crit|fatal|panic|emerg|alert)"?`)

func NewMatcher(keywords []string, exclude string) (*Matcher, error) {
	quoted := make([]string, 0, len(keywords))
	for _, k := range keywords {
		quoted = append(quoted, regexp.QuoteMeta(strings.TrimSpace(k)))
	}
	m := &Matcher{
		// A keyword inside a path or identifier (error-fallback.tsx, /api/error, on_error) doesn't count.
		keywords: regexp.MustCompile(`(?i)(?:^|[^\w\-/.])(?:` + strings.Join(quoted, "|") + `)(?:[^\w\-/.]|\.(?:\s|$)|$)`),
		suffix:   regexp.MustCompile(`\b[A-Z][A-Za-z0-9_]*(?:Error|Exception)\b`),
		quoted:   regexp.MustCompile(`(?i)['"](?:` + strings.Join(quoted, "|") + `)['"]`),
	}
	if exclude != "" {
		re, err := regexp.Compile(exclude)
		if err != nil {
			return nil, fmt.Errorf("QUIETLOGS_EXCLUDE: %w", err)
		}
		m.exclude = re
	}
	return m, nil
}

// noise are lines that contain an error word but report success or zero errors.
var noise = regexp.MustCompile(`(?i)` +
	`\b(?:0|no|zero) (?:errors?|exceptions?|failures?)\b` + // "0 errors"
	`|\berrors?[=:]\s*0\b` + // errors=0
	`|\blevel[=:]"?(?:info|debug|trace|notice)\b` + // structured non-error levels
	`|\[(?:info|debug|notice)\]` + // nginx / kong / openresty levels
	// Access-log lines ("POST /orders HTTP/1.1" 500): the app logs the real error (with its trace)
	// next to them, so counting the access line too only duplicates the incident.
	`|HTTP/[\d.]+" \d{3}\b` +
	`|^(?:During handling of the above exception|The above exception was the direct cause)`)

func (m *Matcher) Match(line string) bool {
	if m.exclude != nil && m.exclude.MatchString(line) {
		return false
	}
	if noise.MatchString(line) {
		return false
	}
	// Keep structured levels, then drop keywords that only appear as quoted values.
	s := levelField.ReplaceAllString(line, " LEVEL_ERROR ")
	if strings.Contains(s, "LEVEL_ERROR") {
		return true
	}
	s = m.quoted.ReplaceAllString(s, " ")
	return m.keywords.MatchString(s) || m.suffix.MatchString(s)
}

// isContinuation reports whether a line belongs to the stack trace above it.
func isContinuation(line string, inPythonTraceback bool) bool {
	if line == "" {
		return false
	}
	if line[0] == ' ' || line[0] == '\t' {
		return true
	}
	t := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(t, "at "),
		strings.HasPrefix(t, "Caused by"),
		strings.HasPrefix(t, "... "),
		strings.HasPrefix(t, "During handling of the above exception"),
		strings.HasPrefix(t, "The above exception was the direct cause"),
		strings.HasPrefix(t, "goroutine "),
		strings.HasPrefix(t, "panic: "),
		strings.HasPrefix(t, "[recovered]"):
		return true
	}
	// Python: the final "ValueError: msg" line is not indented but closes the traceback.
	return inPythonTraceback
}

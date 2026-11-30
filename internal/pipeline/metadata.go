package pipeline

import (
	"regexp"
	"strings"
)

// MetadataPrefix starts the only line sent per error with QUIETLOGS_SEND=metadata.
const MetadataPrefix = "[log text not sent] "

var (
	// TypeError, redis.exceptions.ConnectionError, java.lang.NullPointerException, SIGSEGV, ...
	errorType = regexp.MustCompile(`\b((?:[A-Za-z_][A-Za-z0-9_]*\.)*[A-Z][A-Za-z0-9_]*(?:Error|Exception|Exit|Fault|Panic|Timeout))\b`)
	signal    = regexp.MustCompile(`\b(SIG[A-Z]{3,6})\b`)
	level     = regexp.MustCompile(`(?i)\b(panic|fatal|critical|error|exception|traceback)\b`)
)

// MetadataLine describes an error without any of its text: only the error type (a class or
// signal name) or, failing that, the log level. Used instead of the lines in metadata-only mode.
func MetadataLine(lines []string) string {
	for _, l := range lines {
		if m := errorType.FindAllStringSubmatch(l, -1); len(m) > 0 {
			return MetadataPrefix + clip(m[len(m)-1][1]) // the last one is usually the root cause
		}
	}
	for _, l := range lines {
		if m := signal.FindStringSubmatch(l); m != nil {
			return MetadataPrefix + m[1]
		}
	}
	for _, l := range lines {
		if m := level.FindStringSubmatch(l); m != nil {
			return MetadataPrefix + strings.ToLower(m[1])
		}
	}
	return MetadataPrefix + "error"
}

func clip(s string) string {
	if len(s) > 120 {
		return s[len(s)-120:]
	}
	return s
}

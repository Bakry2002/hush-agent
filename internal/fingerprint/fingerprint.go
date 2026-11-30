// Package fingerprint turns an error line into a stable id, so the same error
// with different numbers, ids or timestamps groups together.
package fingerprint

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
)

var normalizers = []struct {
	re   *regexp.Regexp
	repl string
}{
	// leading timestamps the app itself printed (2026-11-18 10:00:00,123 / 2026-11-18T10:00:00Z)
	// nginx / kong error lines end with per-request context; it never changes the error itself
	{regexp.MustCompile(`,\s*client: .*$`), ""},
	// quoted values that look like paths, URLs or sentences
	{regexp.MustCompile(`"[^"]*[/ ][^"]*"`), "<str>"},
	// URLs and file paths
	{regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s"',)]+`), "<url>"},
	{regexp.MustCompile(`(^|[\s'"(=])/[^\s"',)]+`), "${1}<path>"},
	{regexp.MustCompile(`\d{4}/\d{2}/\d{2}`), "<date>"},
	{regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+\-]\d{2}:?\d{2})?`), "<ts>"},
	{regexp.MustCompile(`\d{2}:\d{2}:\d{2}(?:[.,]\d+)?`), "<time>"},
	{regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`), "<uuid>"},
	{regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`), "<ip>"},
	{regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`), "<hex>"},
	{regexp.MustCompile(`(?i)\b[0-9a-f]{12,}\b`), "<hex>"},
	{regexp.MustCompile(`\d+`), "<n>"},
	{regexp.MustCompile(`\s+`), " "},
}

// Normalize exposes the cleaned-up form (useful for tests and debugging).
func Normalize(line string) string {
	s := line
	for _, n := range normalizers {
		s = n.re.ReplaceAllString(s, n.repl)
	}
	return strings.TrimSpace(s)
}

// Of returns a 16-hex-char fingerprint for an error in a container.
func Of(container, firstLine string) string {
	h := fnv.New64a()
	h.Write([]byte(container))
	h.Write([]byte{0})
	h.Write([]byte(Normalize(firstLine)))
	return fmt.Sprintf("%016x", h.Sum64())
}

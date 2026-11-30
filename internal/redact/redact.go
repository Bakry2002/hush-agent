// Package redact removes secrets and personal data from log lines before they leave the server.
// Redaction is always on; QUIETLOGS_REDACT adds one more user-supplied pattern.
package redact

import (
	"fmt"
	"regexp"
)

type rule struct {
	re   *regexp.Regexp
	repl string
}

// Order matters: specific token formats first, generic key=value last.
var defaultRules = []rule{
	// PEM private keys (single-line logs of them)
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----.*`), "[REDACTED_PRIVATE_KEY]"},
	// user:password@ in URLs (postgres://, redis://, amqp://, https://...)
	{regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://)([^:/\s@]*):([^@/\s]+)@`), "${1}${2}:[REDACTED]@"},
	// Authorization: Bearer / Basic
	{regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9\-._~+/]{8,}=*`), "${1}${2}[REDACTED]"},
	// JWTs
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+`), "[REDACTED_JWT]"},
	// Well-known token formats
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "[REDACTED_AWS_KEY]"},
	{regexp.MustCompile(`\b(sk|pk|rk)_(live|test)_[A-Za-z0-9]{10,}`), "[REDACTED_STRIPE_KEY]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}`), "[REDACTED_API_KEY]"},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`), "[REDACTED_GITHUB_TOKEN]"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), "[REDACTED_SLACK_TOKEN]"},
	{regexp.MustCompile(`\bql_(live|test)_[A-Za-z0-9]{8,}`), "[REDACTED_QUIETLOGS_KEY]"},
	// key=value / key: value / "key":"value" for secret-looking keys
	{regexp.MustCompile(`(?i)("?\b(?:password|passwd|pwd|secret|client_secret|token|access_token|refresh_token|api_?key|apikey|access_?key|private_?key|auth|authorization|cookie|session(?:_?id)?)"?)(\s*[:=]\s*)("?)[^\s"',;&}]+`), "${1}${2}${3}[REDACTED]"},
	// Email addresses
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`), "[EMAIL]"},
}

type Redactor struct {
	rules []rule
}

// New builds a Redactor. extra is an optional user regex; matches become [REDACTED].
func New(extra string) (*Redactor, error) {
	r := &Redactor{rules: append([]rule(nil), defaultRules...)}
	if extra != "" {
		re, err := regexp.Compile(extra)
		if err != nil {
			return nil, fmt.Errorf("QUIETLOGS_REDACT: %w", err)
		}
		r.rules = append(r.rules, rule{re, "[REDACTED]"})
	}
	return r, nil
}

func (r *Redactor) Line(s string) string {
	for _, ru := range r.rules {
		s = ru.re.ReplaceAllString(s, ru.repl)
	}
	return s
}

func (r *Redactor) Lines(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = r.Line(s)
	}
	return out
}

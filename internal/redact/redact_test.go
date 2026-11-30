package redact

import (
	"strings"
	"testing"
)

func TestRedactsCommonSecrets(t *testing.T) {
	r, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ in, mustNotContain string }{
		{"connect failed: postgres://app:s3cr3tPass@db:5432/prod", "s3cr3tPass"},
		{"Authorization: Bearer abcdefghijklmnop.qrstuv", "abcdefghijklmnop"},
		{`login error password=hunter22 user=bob`, "hunter22"},
		{`{"api_key":"zzzzzzzzzzzz","level":"error"}`, "zzzzzzzzzzzz"},
		{"token: abc123def456 rejected", "abc123def456"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig_abc-123 expired", "eyJhbGci"},
		{"AWS key AKIAABCDEFGHIJKLMNOP invalid", "AKIAABCDEFGHIJKLMNOP"},
		{"stripe sk_live_abcdefghijklmnop failed", "sk_live_abcdefghijklmnop"},
		{"openai sk-proj-abcdefghijklmnopqrstuvwxyz failed", "sk-proj-abcdefghijklmnopqrstuvwxyz"},
		{"github ghp_abcdefghijklmnopqrstuvwxyz0123456789 bad", "ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"mail to jane.doe@example.com bounced", "jane.doe@example.com"},
		{"redis://:onlypassword@redis:6379 refused", "onlypassword"},
	}
	for _, c := range cases {
		got := r.Line(c.in)
		if strings.Contains(got, c.mustNotContain) {
			t.Errorf("secret survived:\n in: %s\nout: %s", c.in, got)
		}
	}
}

func TestKeepsOrdinaryErrorText(t *testing.T) {
	r, _ := New("")
	in := "ERROR: connection refused to db:5432 after 3 retries (timeout=30s)"
	if got := r.Line(in); got != in {
		t.Errorf("changed a line with no secrets:\n in: %s\nout: %s", in, got)
	}
}

func TestExtraPattern(t *testing.T) {
	r, err := New(`customer-\d+`)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Line("ERROR billing customer-48213 failed"); strings.Contains(got, "48213") {
		t.Errorf("extra pattern not applied: %s", got)
	}
	if _, err := New(`(`); err == nil {
		t.Error("want error for invalid regex")
	}
}

package docker

import "testing"

func TestSplitRef(t *testing.T) {
	for in, want := range map[string][2]string{
		"ghcr.io/x/agent:latest":   {"ghcr.io/x/agent", "latest"},
		"ghcr.io/x/agent":          {"ghcr.io/x/agent", "latest"},
		"localhost:5000/agent":     {"localhost:5000/agent", "latest"},
		"localhost:5000/agent:1":   {"localhost:5000/agent", "1"},
		"ghcr.io/x/agent@sha256:a": {"ghcr.io/x/agent@sha256:a", ""},
	} {
		if i, tag := splitRef(in); i != want[0] || tag != want[1] {
			t.Errorf("splitRef(%q) = %q, %q", in, i, tag)
		}
	}
}

package pipeline

import "testing"

func TestMetadataLineKeepsOnlyTheErrorType(t *testing.T) {
	cases := []struct {
		lines []string
		want  string
	}{
		{[]string{"Traceback (most recent call last):", `  File "/app/x.py", line 3`, "redis.exceptions.ConnectionError: Error 111 connecting to redis:6379 password=hunter2"}, "redis.exceptions.ConnectionError"},
		{[]string{"TypeError: Cannot read properties of undefined (reading 'email') user=ana@example.com"}, "TypeError"},
		{[]string{`Exception in thread "main" java.lang.NullPointerException: name is null`, "\tat com.shop.Api.run(Api.java:42)"}, "java.lang.NullPointerException"},
		{[]string{"panic: runtime error: invalid memory address", "[signal SIGSEGV: segmentation violation]"}, "SIGSEGV"},
		{[]string{"2026-11-19 ERROR payment failed for card 4242 4242 4242 4242"}, "error"},
	}
	for _, c := range cases {
		got := MetadataLine(c.lines)
		if got != MetadataPrefix+c.want {
			t.Errorf("MetadataLine(%q) = %q, want %q", c.lines[len(c.lines)-1], got, MetadataPrefix+c.want)
		}
	}
}

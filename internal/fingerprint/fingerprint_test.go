package fingerprint

import "testing"

func TestSameErrorDifferentDetailsSameFingerprint(t *testing.T) {
	a := Of("api", "2026-11-18 10:00:01,123 ERROR request 8f14e45f-ceea-467a-9575-1c1e3b1a2b3c failed after 1532ms from 10.0.0.12:443")
	b := Of("api", "2026-11-18 11:42:59,999 ERROR request 1c1e3b1a-ceea-467a-9575-8f14e45f2b3c failed after 87ms from 10.0.3.7:8080")
	if a != b {
		t.Errorf("want equal fingerprints, got %s vs %s", a, b)
	}
}

func TestDifferentErrorsOrContainersDiffer(t *testing.T) {
	base := Of("api", "ERROR connection refused")
	if base == Of("api", "ERROR out of memory") {
		t.Error("different messages should differ")
	}
	if base == Of("worker", "ERROR connection refused") {
		t.Error("different containers should differ")
	}
	if len(base) != 16 {
		t.Errorf("want 16 hex chars, got %q", base)
	}
}

func TestNginxTimeoutsGroupDespiteDifferentRequests(t *testing.T) {
	a := Of("kong", `2026/11/18 08:54:53 [error] 2568#0: *33394 upstream timed out (110: Connection timed out) while reading response header from upstream, client: 172.19.0.1, server: kong, request: "GET /app/tasks/a.tsx?t=1 HTTP/1.1", upstream: "http://172.19.0.7:8080/app/tasks/a.tsx", host: "localhost:8000", request_id: "4c5b384612cea414045181775efe7e10"`)
	b := Of("kong", `2026/11/18 08:55:13 [error] 2570#0: *33399 upstream timed out (110: Connection timed out) while reading response header from upstream, client: 172.19.0.1, server: kong, request: "GET /src/index.css HTTP/1.1", upstream: "http://172.19.0.7:8080/src/index.css", host: "localhost:8000", referrer: "http://localhost:8000/", request_id: "2362f3600bb8c50e4d4fc73ac49df56a"`)
	if a != b {
		t.Errorf("want same fingerprint:\n%s\n%s", Normalize(`2026/11/18 08:54:53 [error] 2568#0: *33394 upstream timed out (110: Connection timed out) while reading response header from upstream, client: 172.19.0.1, server: kong`), Normalize(`2026/11/18 08:55:13 [error] 2570#0: *33399 upstream timed out (110: Connection timed out) while reading response header from upstream, client: 172.19.0.1, server: kong, referrer: "x"`))
	}
}

func TestDifferentConstraintsStayDistinct(t *testing.T) {
	if Of("db", `ERROR: duplicate key value violates unique constraint "users_pkey"`) ==
		Of("db", `ERROR: duplicate key value violates unique constraint "orders_pkey"`) {
		t.Error("different constraints should differ")
	}
}

func TestDifferentPathsSameErrorGroup(t *testing.T) {
	if Of("api", "ENOENT: no such file or directory, open '/data/a/1.json'") !=
		Of("api", "ENOENT: no such file or directory, open '/data/b/2.json'") {
		t.Error("paths should be normalized")
	}
}

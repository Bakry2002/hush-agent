# Contributing

Thanks for helping. Bug reports, better error detection and new redaction rules are the most useful contributions.

## Before you start

- **Small fixes** (a typo, a missed secret format, a stack trace that isn't grouped right): open a pull request.
- **Anything bigger**: open an issue first so we can agree on the approach before you spend time on it.
- **Security problems**: not here, see [SECURITY.md](SECURITY.md).

## Working on the code

You need Go (the version in `go.mod`) and, for the full loop, Docker.

```bash
go test -race ./...
go vet ./...
gofmt -l .        # should print nothing
docker compose -f docker-compose.dev.yml up --build   # agent + mock backend + test containers
```

A few rules the code follows, so reviews go quickly:

- **Standard library only.** No new dependencies; the agent touches the Docker socket, so less code is safer code.
- **Read-only Docker access**, except the opt-in self-update.
- **Never send more than today.** Anything new that leaves the server needs a line in [`docs/protocol.md`](docs/protocol.md)
  and a test.
- **Every redaction rule has a test** in `internal/redact/redact_test.go`, with an example it must catch and one it
  must leave alone.
- Keep `QUIETLOGS_*` setting names working; existing installs rely on them.

## Pull requests

- One change per pull request, with a short description of why.
- Tests pass (`go test -race ./...`) and `gofmt` is clean. CI checks both.
- If it changes what users see or configure, update the README.

By contributing you agree your work is released under the [MIT License](LICENSE).

<p align="center">
  <a href="https://hushlogs.com">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.png">
      <img alt="Hush agent" src="docs/assets/logo-light.png" height="60">
    </picture>
  </a>
</p>

<p align="center"><strong>Your next outage, explained in one message.</strong></p>

<p align="center">
  <a href="https://github.com/Bakry2002/hush-agent/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Bakry2002/hush-agent/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-3ee6a0.svg"></a>
  <a href="https://github.com/users/Bakry2002/packages/container/package/quietlogs-agent"><img alt="Image on ghcr.io" src="https://img.shields.io/badge/ghcr.io-quietlogs--agent-3ee6a0.svg"></a>
</p>

<p align="center">
  <a href="https://hushlogs.com">Website</a> ·
  <a href="#install">Install</a> ·
  <a href="docs/protocol.md">What it sends</a> ·
  <a href="https://hushlogs.com/examples">Example alerts</a>
</p>

---

The open-source agent behind [Hush Logs](https://hushlogs.com). It runs next to your Docker containers, reads their
logs and events through the Docker socket, keeps only the errors and crashes, removes secrets, groups repeats, and
sends the result to Hush. Hush explains what broke and sends one message to Slack, Discord, Teams, Telegram or email.

It's open source so you can read exactly what runs on your server before you give it access to Docker.

- **Small**: one static Go binary on a `scratch` image, about 7 MB, around 20 MB of memory.
- **No dependencies**: Go standard library only. No third-party code touches your Docker socket.
- **Errors only**: normal log lines never leave the server. You can also send no log text at all.
- **Secrets removed first**: passwords, tokens, API keys, connection strings and emails are stripped on your server.
- **No open ports**: it only makes outgoing HTTPS requests.

## Install

You need a free Hush account for the API key: [hushlogs.com](https://hushlogs.com) → Settings → API keys.

On Linux or macOS, one line (the script only runs the `docker run` below for you, [read it here](https://hushlogs.com/install)):

```bash
curl -fsSL https://hushlogs.com/install | sh -s -- --key ql_live_xxx
```

Or run Docker yourself:

```bash
docker run -d --name quietlogs-agent --restart unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -e QUIETLOGS_API_KEY=ql_live_xxx \
  ghcr.io/bakry2002/quietlogs-agent:latest
```

Or with Docker Compose, using [`deploy/docker-compose.yml`](deploy/docker-compose.yml):

```bash
QUIETLOGS_API_KEY=ql_live_xxx docker compose -f deploy/docker-compose.yml up -d
```

Within a minute the server shows up in your Hush dashboard.

**Using Coolify, Dokploy or Portainer?** Coolify and Dokploy: create a Docker Compose service, paste
`deploy/docker-compose.yml` and set `QUIETLOGS_API_KEY`. Portainer: Settings → App Templates → add
`https://hushlogs.com/templates/portainer.json`, then pick "Hush Logs Agent". On Unraid, the template is in
[`unraid/`](unraid/).

## What it reads, and what it sends

The agent calls only these Docker API endpoints, all read-only:
`/info`, `/containers/json`, `/containers/{id}/json`, `/containers/{id}/logs`, `/events`.
(The exception is updating itself, which is off unless you turn it on; see [Updates](#updates).)

Every 10 seconds, if anything happened, it sends one batch:

- **Errors**: each distinct error once, with a count and one sample (the line plus up to 30 stack-trace lines).
  Python, Java, Node and Go traces are kept together. Lines are matched by words like `error`, `fatal`,
  `panic`, `traceback` and exception names; everything else stays on your server.
- **Crashes**: a container exiting with a non-zero code that nobody asked for, and out-of-memory kills.
  A `docker stop`, `restart` or redeploy is not a crash.
- **Changes**: a container starting on a new image (a deploy), starting, or stopping cleanly. Only the container
  name and image name and ID. Never its environment, labels or command line.

Plus a heartbeat every 60 seconds with the list of running containers (name, image, state) and the agent's own
memory and CPU use.

Every request is documented field by field in [`docs/protocol.md`](docs/protocol.md). To see exactly what would be
sent without sending anything, run with `QUIETLOGS_DRY_RUN=true`: batches are printed instead.

### Secrets are removed on your server

Before anything is sent, the agent removes:

- passwords in URLs (`postgres://app:[REDACTED]@db`)
- `Bearer` and `Basic` tokens, and JWTs
- AWS, Stripe, OpenAI, GitHub and Slack keys, and PEM private keys
- the value of any key named like `password`, `secret`, `token`, `api_key`, `cookie` or `session`
- email addresses

The rules are in [`internal/redact/redact.go`](internal/redact/redact.go), with tests next to them. Add your own
pattern with `QUIETLOGS_REDACT`. If you'd rather send no log text at all, set `QUIETLOGS_SEND=metadata`: only the
error type (like `ConnectionError`), counts and container events leave the server.

### Limiting what it can reach

`:ro` on the socket stops the agent from replacing the socket file, but anything that can talk to the Docker socket
can use the whole Docker API. To enforce read-only access, put
[docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy) in front with `CONTAINERS=1 EVENTS=1 INFO=1`
and set `DOCKER_HOST=tcp://socket-proxy:2375`. Automatic updates can't work through the proxy, and the dashboard
says so.

To skip a container, start it with the label `quietlogs.ignore=true`. To watch only some, set
`QUIETLOGS_CONTAINERS=api,worker`.

## Settings

| Variable | Default | What it does |
| --- | --- | --- |
| `QUIETLOGS_API_KEY` | required | Your key from the Hush dashboard |
| `QUIETLOGS_ENDPOINT` | Hush's backend | Where to send; `/ingest` and `/heartbeat` are added |
| `QUIETLOGS_SERVER_NAME` | Docker host name | Name shown in the dashboard |
| `QUIETLOGS_CONTAINERS` | all | Comma-separated container names to watch |
| `QUIETLOGS_SEND` | `errors` | `metadata`: send no log text, only error types, counts and events |
| `QUIETLOGS_FILTER` | `error,critical,fatal,panic,traceback,exception` | Words that mark an error line (whole words, any case). Names like `TypeError` always match |
| `QUIETLOGS_EXCLUDE` | (none) | Regex; matching lines are ignored, e.g. `healthcheck\|ECONNRESET` |
| `QUIETLOGS_REDACT` | (none) | Extra regex to redact, on top of the built-in rules |
| `QUIETLOGS_BATCH_SIZE` | `50` | Distinct errors per batch before sending early |
| `QUIETLOGS_BATCH_INTERVAL` | `10s` | Longest wait before sending a batch |
| `QUIETLOGS_AUTO_UPDATE` | (unset) | `false` locks automatic updates off on this server |
| `QUIETLOGS_DRY_RUN` | `false` | Print batches instead of sending them (no API key needed) |
| `QUIETLOGS_DEBUG` | `false` | Verbose logs |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | `unix://` or `tcp://` |

The settings and container still say `quietlogs`, the product's earlier name, so existing installs keep working.

## Updates

One command on the server:

```bash
docker run --rm --pull always -v /var/run/docker.sock:/var/run/docker.sock ghcr.io/bakry2002/quietlogs-agent:latest update
```

It starts the newest image once as an updater. The updater finds the `quietlogs-agent` container, starts a new one
on the new image with the same settings, and removes the old one once the new one has stayed up for a few seconds.
If the new one doesn't stay up, the old one is started again. With Docker Compose you can instead run
`docker compose pull && docker compose up -d`.

**Automatic updates** are off by default. You can turn them on per server in the dashboard; the agent then runs the
same updater itself when a new version is released. `QUIETLOGS_AUTO_UPDATE=false` makes sure that never happens,
whatever the dashboard says. This is the only time the agent uses Docker for more than reading: it pulls its own
image and replaces its own container.

## Build and develop

```bash
go test ./...
go vet ./...
docker build -t hush-agent:dev .
```

Full local loop, with a mock backend that prints whatever the agent sends and a few containers that misbehave on
purpose:

```bash
docker compose -f docker-compose.dev.yml up --build
```

Within about 15 seconds the `mockserver` output shows a heartbeat, repeated errors grouped (`x2`, `x3`…), a Python
traceback kept together, `password=[REDACTED]` and `[EMAIL]`, and a crash event. Stop with Ctrl+C, then
`docker compose -f docker-compose.dev.yml down`.

On Windows, run the agent in a container as above: Docker Desktop exposes the API through a named pipe that the
standard library can't open.

To try the real service with some sample errors, see [`examples/demo-errors.yml`](examples/demo-errors.yml).

## Questions

**Can I use it without Hush?** The agent is written for the Hush backend, but the protocol is plain JSON over HTTPS
and fully documented in [`docs/protocol.md`](docs/protocol.md). You can point `QUIETLOGS_ENDPOINT` at anything that
accepts it, or use `QUIETLOGS_DRY_RUN=true` to see the batches locally.

**Is Hush itself open source?** No. The agent is (MIT). The service that explains errors and sends alerts is hosted
at [hushlogs.com](https://hushlogs.com), with a free plan.

**Found a security problem?** Please don't open an issue. See [SECURITY.md](SECURITY.md).

Contributions are welcome, see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE) © 2026 Abdullah Bakry

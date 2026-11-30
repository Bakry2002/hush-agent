# What the agent sends

This is everything the agent sends to the Hush backend, request by request. Nothing else leaves your server.
It's also the contract the backend relies on, so a change here is a change on both sides.

Base URL: `QUIETLOGS_ENDPOINT` (e.g. `https://<deployment>.convex.site`, or `http://mockserver:9090` in dev).

## Common headers

| Header | Value |
| --- | --- |
| `X-API-Key` | The user's API key (`ql_live_…`) |
| `Content-Type` | `application/json` |
| `Content-Encoding` | `gzip` (request body is gzip-compressed JSON) |
| `User-Agent` | `quietlogs-agent/<version>` |

## `POST /ingest`

Sent when a batch is full (`QUIETLOGS_BATCH_SIZE` distinct entries) or every `QUIETLOGS_BATCH_INTERVAL`, whichever comes first. Never sent empty.

```json
{
  "serverName": "my-vps-01",
  "agentVersion": "0.1.0",
  "sentAt": "2026-11-18T10:00:10Z",
  "entries": [
    {
      "container": "redis",
      "containerId": "4f1c2a9b7e3d",
      "stream": "stderr",
      "fingerprint": "a3f9c2e1b4d5f607",
      "count": 12,
      "firstSeen": "2026-11-18T10:00:01.123Z",
      "lastSeen": "2026-11-18T10:00:09.987Z",
      "lines": [
        "Traceback (most recent call last):",
        "  File \"/app/main.py\", line 10, in <module>",
        "ValueError: bad input"
      ]
    }
  ],
  "events": [
    {
      "container": "worker",
      "containerId": "9b7e3d4f1c2a",
      "action": "die",
      "exitCode": 137,
      "oomKilled": false,
      "time": "2026-11-18T10:00:05Z"
    }
  ],
  "changes": [
    {
      "container": "api",
      "containerId": "4f1c2a9b7e3d",
      "kind": "deploy",
      "image": "shop/api:v2.3",
      "imageId": "sha256:9c1e…",
      "previousImage": "shop/api:v2.2",
      "previousImageId": "sha256:51ab…",
      "time": "2026-11-18T09:57:40Z"
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `entries[].fingerprint` | Hash of the container name + normalized first line (numbers, UUIDs, hex ids and IPs replaced). Same error = same fingerprint across batches and restarts. |
| `entries[].count` | How many times this fingerprint occurred in this batch window. |
| `entries[].lines` | One sample occurrence: the matched line plus its continuation lines (stack trace), max 30 lines, secrets already redacted. A logged error header followed by a Python traceback is one entry. Longer traces keep the first 10 and last 19 lines with a `    ... N lines omitted ...` line between, so the exception at the bottom is always included (agent 0.3.0+). HTTP access-log lines are never sent: the app's own error carries the cause. |
| `events[].action` | `die` (only when `exitCode` ≠ 0), `oom`, or `restart`. |
| `changes[]` | Agent 0.4.0+, optional. What changed on the server, used to answer "what changed before this error?". Older agents leave it out; a malformed list is ignored, not rejected. |
| `changes[].kind` | `deploy`: a container started on a different image than the last time it ran under that name (a new build or tag). `start`: started on the same image. `stop`: exited cleanly (exit 0). Crashes, OOM kills and restarts come from `events`. |
| `changes[].image` / `previousImage` | Image name as Docker reports it. `imageId` / `previousImageId` are the image IDs, so a rebuilt `:latest` still shows as a deploy. The agent only knows the previous image for containers it has seen since it started. |
| `events[].oomKilled` | For `die`: whether Docker reports the container was killed for running out of memory (`docker inspect` → `State.OOMKilled`). Omitted if the container was already removed. Exit code 137 alone only means SIGKILL. |

Responses: `202` accepted · `400` bad payload (agent drops it) · `401` bad key (agent drops it and logs an error) · `429` / `5xx` (agent retries with backoff).

## `POST /heartbeat`

Sent on start and every 60 seconds.

```json
{
  "serverName": "my-vps-01",
  "agentVersion": "0.1.0",
  "sentAt": "2026-11-18T10:01:00Z",
  "containers": [
    { "name": "redis", "id": "4f1c2a9b7e3d", "image": "redis:7", "state": "running" }
  ],
  "stats": { "rssBytes": 6291456, "cpuSeconds": 12.4, "goroutines": 14, "uptimeSeconds": 86400 },
  "selfUpdate": { "capable": true, "locked": false, "lastAttemptAt": "2026-11-18T09:00:00Z" }
}
```

| Field | Meaning |
| --- | --- |
| `stats` | Optional (agent 0.3.0+; omitted where `/proc` is unavailable). The agent's own footprint: resident memory in bytes, CPU seconds used since start (user + system), goroutine count, seconds since start. The backend turns two consecutive `cpuSeconds` samples into a CPU percentage. Older agents simply don't send it. |

| `selfUpdate` | Optional (agent 0.4.0+). `capable`: the agent found its own container and the Docker socket mount, so it can start the updater; otherwise `reason` says why. `locked`: `QUIETLOGS_AUTO_UPDATE=false` is set on the server. `lastAttemptAt` / `lastError`: the last automatic update and, if it didn't finish, what went wrong. Malformed values are ignored. |

Response: `202` with

```json
{ "status": "accepted", "autoUpdate": false, "latestAgentVersion": "0.4.0" }
```

`autoUpdate` is the per-server switch in the dashboard (off unless the user turns it on). When it is `true`, `latestAgentVersion` is newer than the agent's own version, and the agent isn't locked, the agent pulls **its own image name** with the `:latest` tag and starts a short-lived `quietlogs-agent-updater` container running `quietlogs-agent update`. The backend never sends an image name. A failed update is reported in `lastError`, the updater container is kept for `docker logs`, and the same version isn't tried again for an hour.

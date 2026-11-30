# Changelog

## 0.4.4

- First public release. Same agent as 0.4.3, now open source under the MIT license.
- `QUIETLOGS_ENDPOINT` now defaults to Hush's backend, so `docker run` with only an API key works.
- Go module renamed to `github.com/bakry2002/hush-agent`.

## 0.4.3

- A container stopped on purpose (`docker stop`, `restart`, `kill`, `rm -f`, Compose) is recorded as a stop, not a
  crash. `docker restart` is no longer reported as an event.

## 0.4.0 to 0.4.2

- Tracks deploys, starts and clean stops, so Hush can say which change set an error off.
- `update` command and opt-in automatic updates, with rollback if the new version doesn't stay up.

## 0.3.0

- Long stack traces keep the first and last lines, so the exception at the bottom is always included.
- Reports its own memory and CPU use in the heartbeat.

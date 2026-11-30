# Security

The agent has access to your Docker socket, so security reports matter a lot here. Thank you for looking.

## Reporting a problem

Please **don't open a public issue**. Instead, either:

- use GitHub's private reporting: the **Security** tab of this repository → **Report a vulnerability**, or
- email **support@hushlogs.com** with "Security" in the subject.

Include what you found, how to reproduce it, and which version (`docker run --rm ghcr.io/bakry2002/quietlogs-agent:latest version`).

You'll get a reply within 3 days. Once it's fixed and released, I'm happy to credit you in the release notes if you'd like.

## What counts

Anything that lets the agent, or someone abusing it, do more than it should. For example:

- a secret that gets past the redaction rules and is sent
- log lines sent when `QUIETLOGS_SEND=metadata` is set
- Docker API calls beyond reading, other than the opt-in self-update
- a way to make the agent run something it shouldn't through the update flow

Problems with the hosted service at hushlogs.com can go to the same email.

## Supported versions

Only the latest release gets fixes. Update with:

```bash
docker run --rm --pull always -v /var/run/docker.sock:/var/run/docker.sock ghcr.io/bakry2002/quietlogs-agent:latest update
```

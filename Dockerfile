# syntax=docker/dockerfile:1

# ---- build: compiles the agent and the dev mock server (stdlib only, no downloads) ----
# Runs on the build machine's own platform and cross-compiles (fast multi-arch builds, no emulation).
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY . .
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/quietlogs-agent . \
 && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/mockserver ./cmd/mockserver

# ---- mockserver: fake backend for local testing (docker-compose.dev.yml) ----
FROM scratch AS mockserver
COPY --from=build /out/mockserver /mockserver
EXPOSE 9090
ENTRYPOINT ["/mockserver"]

# ---- agent: the image users run (default target, keep it last) ----
FROM scratch AS agent
# scratch has no CA bundle; without this every HTTPS upload fails with an x509 error
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/quietlogs-agent /quietlogs-agent
ENV QUIETLOGS_HEALTH_ADDR=127.0.0.1:8080
# scratch has no curl, so the binary checks itself
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/quietlogs-agent", "health"]
ENTRYPOINT ["/quietlogs-agent"]

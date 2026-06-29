# syntax=docker/dockerfile:1

# Base images use floating tags for convenience. For reproducible CI / Helm
# builds, pin them by digest (e.g. golang:1.25-alpine@sha256:… , alpine:3.21@sha256:…).

###############################################################################
# Build stage — compile a static `lathe` binary.
###############################################################################
FROM golang:1.25-alpine AS build

WORKDIR /src

# Download modules first so they cache across source-only rebuilds.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Version/commit are stamped when the build supplies them (CI / the future Helm
# chart can pass --build-arg); they default to a generic value otherwise. The
# ldflags package path must match internal/buildinfo (see AGENTS.md).
ARG VERSION=docker
ARG COMMIT=unknown
RUN CGO_ENABLED=0 go build \
      -trimpath \
      -ldflags "-s -w \
        -X github.com/devenjarvis/lathe/internal/buildinfo.Version=${VERSION} \
        -X github.com/devenjarvis/lathe/internal/buildinfo.Commit=${COMMIT}" \
      -o /out/lathe .

###############################################################################
# Runtime stage — minimal Alpine, non-root, serves over the network.
###############################################################################
FROM alpine:3.21

# HOME drives where lathe resolves ~/.lathe, so it's set explicitly and a
# non-root user owns it. Running as non-root keeps the container — and the
# future Kubernetes Pod — off uid 0. The uid/gid are pinned (not Alpine's
# auto-allocated 100) so a deployment can set them deterministically — e.g.
# Kubernetes securityContext { runAsUser: 10001, runAsGroup: 10001, fsGroup: 10001 }.
ENV HOME=/home/lathe
RUN addgroup -g 10001 -S lathe \
 && adduser -u 10001 -S -G lathe -h "${HOME}" lathe \
 && mkdir -p "${HOME}/.lathe/tutorials" /var/lib/lathe/progress \
 && chown -R lathe:lathe "${HOME}/.lathe" /var/lib/lathe

COPY --from=build /out/lathe /usr/local/bin/lathe

# Container defaults — all overridable at run time:
#   LATHE_HOST=0.0.0.0       bind all interfaces (loopback would be unreachable
#                            from outside the container)
#   LATHE_PROGRESS_DIR=...    persist reading progress on a dedicated, writable
#                            volume. Deliberately OUTSIDE ~/.lathe so the whole
#                            ~/.lathe (tutorials + voices) can be one read-only
#                            mount — e.g. a git-synced library — with no nested
#                            RW volume and nothing for a git-sync sidecar to
#                            clobber.
#   LATHE_USER_HEADER=...     per-user progress keys off this request header,
#                            which an ingress auth proxy sets (oauth2-proxy /
#                            nginx-ingress emit X-Forwarded-User by default)
ENV LATHE_HOST=0.0.0.0 \
    LATHE_PORT=4242 \
    LATHE_PROGRESS_DIR=/var/lib/lathe/progress \
    LATHE_USER_HEADER=X-Forwarded-User

EXPOSE 4242

# Reading progress is written to LATHE_PROGRESS_DIR (above). For plain Docker,
# mount a volume there to keep it across container removal:
#   -v lathe-progress:/var/lib/lathe/progress
# (chown the host dir / set the Pod's fsGroup to 10001 so it's writable by the
# container user; the server logs a warning at startup if it isn't.)
#
# Deliberately NOT declared as a VOLUME: in Kubernetes a Dockerfile VOLUME
# becomes a surprise writable anonymous mount that overrides the chart's intent
# (it would re-enable progress even when the chart disables it). The chart
# manages the progress volume explicitly. Tutorials likewise aren't baked in:
# mount them read-only at run time (under ~/.lathe), or bake them into a derived
# image (FROM this image; COPY your-tutorials /home/lathe/.lathe/tutorials).

USER lathe
WORKDIR /home/lathe

# Plain-Docker health check (Kubernetes uses its own probes and ignores this).
# It probes $LATHE_PORT, so change the port via $LATHE_PORT — not a bare
# `--port` override on the CMD — to keep the check in sync with the listener.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null "http://127.0.0.1:${LATHE_PORT}/" || exit 1

# `lathe` is the entrypoint so the image doubles as the CLI (override the CMD to
# run another subcommand); the default command serves headlessly.
ENTRYPOINT ["lathe"]
CMD ["serve", "--open=false"]

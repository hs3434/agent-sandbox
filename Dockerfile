# agent-sandbox daemon — ghcr.io/hs3434/agent-sandbox
#
# The daemon IS the distribution channel: this image carries the sandboxd
# binary with both companion servers embedded (linux + windows + sha256
# manifest) — companion deployment to remote machines works exactly as it
# does from a bare binary.
#
# Runtime contract (§13.1 dual-path):
#   - talks to the HOST docker daemon via the mounted socket (docker-out-
#     of-docker, never DinD) — pkg/container uses client.FromEnv
#   - config must set docker.containerized=true + docker.work_home_host
#     when the work_home bind mount's host path differs from the container
#     path (Validate enforces at startup)
#   - non-root by hygiene: uid 1000 owns work_home; the docker.sock group
#     id is host-specific, so compose wiring adds the group at runtime
#     (group_add) rather than baking a wrong gid into the image
FROM golang:1.26-alpine AS build
# GOPROXY overridable at build time: restricted-network environments
# (rootless netns, egress-filtered CI) point it at a reachable mirror.
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# assets must be rebuilt in-image: the embedded companion binaries and
# their sha256 manifest are git-tracked artifacts, but the release gate
# is "manifest matches the binaries built NOW" (build.sh enforces pairing)
RUN GOOS=linux GOARCH=amd64 sh cmd/sandboxd/assets/build.sh \
 && go build -ldflags "-s -w -X github.com/hs3434/agent-sandbox/internal/mcpserver.Version=${VERSION:-dev}" \
      -o /out/sandboxd ./cmd/sandboxd

FROM alpine:latest
# git + openssh: the daemon shells out to both (file_search rg->grep runs
# remotely; ssh is the ssh-axis transport). tini reaps what the in-process
# poller cannot see (the sandbox-mcp production lesson).
RUN for i in 1 2 3; do apk add --no-cache ca-certificates git openssh-client tini && break || sleep 5; done \
 && adduser -D -u 1000 sandboxd
COPY --from=build /out/sandboxd /usr/local/bin/sandboxd
USER sandboxd
WORKDIR /home/sandboxd
# HTTP is the container-native transport; stdio stays available by
# overriding the entrypoint (docker run -i ... sandboxd -config ...).
ENTRYPOINT ["/sbin/tini", "--", "sandboxd", "-http", ":8011"]

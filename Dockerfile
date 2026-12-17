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
#   - root by declaration: the container IS a declared trust domain (the
#     same ruling as D-17 for ssh targets — the operator's compose file is
#     the trust decision). Root sidesteps the bind-mount identity problem
#     (mounted config/keys keep host ownership) and needs no socket group
#     gymnastics; the isolation boundary is the container, not the uid.
#     (Rootless-docker hosts: the userns-mapped socket is unreachable from
#     the container regardless — those deployments ride the ssh axis, see
#     docker-compose.image.yml.)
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
# remotely; ssh is the ssh-axis transport). tini is PID 1 and reaps what
# the in-process poller cannot see (the sandbox-mcp production lesson).
RUN for i in 1 2 3; do apk add --no-cache ca-certificates git openssh-client tini && break || sleep 5; done
COPY --from=build /out/sandboxd /usr/local/bin/sandboxd
WORKDIR /var/lib/sandboxd
# HTTP is the container-native transport; stdio stays available by
# overriding the entrypoint (docker run -i ... sandboxd -config ...).
ENTRYPOINT ["/sbin/tini", "--", "sandboxd", "-http", ":8011"]

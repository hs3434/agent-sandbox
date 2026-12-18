# agent-sandbox daemon — ghcr.io/hs3434/agent-sandbox
#
# Binary-image form (goreleaser-idiomatic): the release pipeline builds
# the sandboxd binary (ldflags version injection, embedded companion
# servers + sha256 manifest via the before-hook) and hands it to this
# Dockerfile as the entire build context. The image only adds runtime
# dependencies — no toolchain, no source, fast pulls.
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
#     wiring; the isolation boundary is the container, not the uid.
#     (Rootless-docker hosts: mount the PER-USER socket — see compose.)
# alpine:3.21 pinned (not latest) — release builds must be reproducible.
# Note for local verification: `docker buildx` via goreleaser resolves
# base images through the daemon's registry mirror (flaky mirrors EOF);
# plain `docker build` uses the local store and works. CI (GitHub
# runners, no mirror) is unaffected.
FROM alpine:3.21
# git + openssh: the daemon shells out to both (file_search rg->grep runs
# remotely; ssh is the ssh-axis transport). tini is PID 1 and reaps what
# the in-process poller cannot see (the sandbox-mcp production lesson).
RUN for i in 1 2 3; do apk add --no-cache ca-certificates git openssh-client tini && break || sleep 5; done
COPY sandboxd /usr/local/bin/sandboxd
WORKDIR /var/lib/sandboxd
# HTTP is the container-native transport; stdio stays available by
# overriding the entrypoint (docker run -i ... sandboxd -config ...).
ENTRYPOINT ["/sbin/tini", "--", "sandboxd", "-http", ":8011"]

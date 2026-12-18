#!/bin/sh
# agent-sandbox bootstrap — container path.
#
# Prepares the deployment directory next to docker-compose.image.yml:
# generates sandbox.yaml + tokens.txt + dir layout with a random bearer
# token, picks a free host port, and starts compose. The daemon runs as
# root in its container (declared trust domain — see compose header); no
# uid/gid wiring is needed.
#
# Usage:
#   scripts/bootstrap-container.sh                 # defaults next to PWD
#   BOOTSTRAP_DIR=/opt/sbx scripts/bootstrap-container.sh
set -eu

REPO="hs3434/agent-sandbox"
BOOTSTRAP_DIR="${BOOTSTRAP_DIR:-$PWD/agent-sandbox-deploy}"
# Absolute is mandatory BEFORE cd: §13.1 writes the host-side work path
# into sandbox.yaml, and the docker daemon resolves it against the HOST
# filesystem — a relative dir would bake "deploy/work" into the config
# (resolves to nothing from the daemon's viewpoint) and nest deploy/deploy.
case "$BOOTSTRAP_DIR" in
    /*) ;;
    *)  BOOTSTRAP_DIR="$PWD/$BOOTSTRAP_DIR" ;;
esac

say() { printf '\033[1;32m==>\033[0m %s\n' "$1"; }
die() { printf '\033[1;31merror:\033[0m %s\n' "$1" >&2; exit 1; }

command -v docker >/dev/null 2>&1 || die "docker not found on PATH"
docker info >/dev/null 2>&1 || die "docker daemon unreachable"

mkdir -p "$BOOTSTRAP_DIR"
cd "$BOOTSTRAP_DIR"

# --- fetch the compose reference ---
# Idempotent for user edits, but a stale copy from an older release would
# silently miss new wiring (e2e hit this: old ports line ignored SBX_PORT).
# Fresh deploys fetch current main; existing dirs are kept as-is — the
# "re-bootstrap an old deploy dir" path is out of scope for now.
if [ ! -f docker-compose.image.yml ]; then
    say "fetching docker-compose.image.yml..."
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/main/docker-compose.image.yml" -o docker-compose.image.yml \
        || die "fetch failed — grab it from the repo manually"
fi

# --- sandbox.yaml (never overwrite) ---
if [ -f sandbox.yaml ]; then
    say "config exists: sandbox.yaml (kept)"
else
    # host-side work dir: the daemon (in-container) creates bind mounts
    # from THIS path — §13.1 dual-path (containerized=true demands it).
    # BOOTSTRAP_DIR was absolutized at the top of the script (before cd).
    host_work="$BOOTSTRAP_DIR/work"
    mkdir -p "$host_work" ssh
    cat > sandbox.yaml << EOF
storage:
  work_home: /var/lib/sandboxd/work
docker:
  # §13.1: the daemon runs containerized — container_create bind mounts
  # are built from the HOST path below, not the container-side path.
  containerized: true
  work_home_host: ${host_work}

# machines:
#   my-win-box:
#     host: 192.168.1.50
#     user: me
#     key: /etc/sandboxd/ssh/id_ed25519
#     os_type: windows
EOF
    chmod 600 sandbox.yaml
    say "config skeleton: sandbox.yaml (edit machines: to declare targets)"
fi

# --- tokens.txt: random bearer token (never overwrite) ---
if [ -f tokens.txt ]; then
    say "tokens exist: tokens.txt (kept)"
else
    if command -v openssl >/dev/null 2>&1; then
        tok=$(openssl rand -base64 32 | tr -d '\n')
    else
        tok="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
    fi
    printf '%s\n' "$tok" > tokens.txt
    chmod 600 tokens.txt
    say "token written: tokens.txt — client header: Authorization: Bearer <token>"
fi

# --- host port + socket source ---
# Rootless docker: the mountable socket is the PER-USER one — the rootlesskit
# compat path /var/run/docker.sock crosses the userns boundary (shows
# nobody:65534 inside any container) and must NOT be mounted. The per-user
# socket + a root container userns-map to each other and connect (the
# python predecessor's production wiring). SOCKET_SRC defaults to the
# rootful path when no per-user socket exists.
if [ -S "${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/docker.sock" ]; then
    sock="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/docker.sock"
else
    sock="/var/run/docker.sock"
fi
if ! grep -q SBX_PORT .env 2>/dev/null; then
    if nc -z 127.0.0.1 8011 2>/dev/null; then port=8012; else port=8011; fi
    printf 'SBX_PORT=%s\nSOCKET_SRC=%s\n' "$port" "$sock" > .env
    say "SBX_PORT=${port}  SOCKET_SRC=${sock}"
fi

# --- up ---
# --env-file is REQUIRED: a non-standard compose filename does not get the
# automatic .env load (found in e2e — SBX_PORT silently fell back to 8011).
ENVFILE="$BOOTSTRAP_DIR/.env"
say "starting: docker compose -f docker-compose.image.yml --env-file .env up -d"
docker compose -f docker-compose.image.yml --env-file "$ENVFILE" -p sandboxd up -d 2>&1 | grep -v '^ sandboxd Pulling' || \
    die "compose up failed (docker compose plugin missing? network can't reach ghcr.io before v0.2.0 ships?)"

sleep 3
# report the actual port (SBX_PORT may have skipped a busy 8011)
port=$(grep SBX_PORT "$ENVFILE" | cut -d= -f2)
say "health: $(curl -s "http://127.0.0.1:${port}/health" || echo 'daemon not answering yet — check docker logs sandboxd')"
say "done. next:"
say "  1. edit sandbox.yaml — declare your machines (keys go in ./ssh/, mounted ro)"
say "  2. docker compose -f docker-compose.image.yml -p sandboxd restart"
say "  3. MCP client endpoint: http://127.0.0.1:${port}/mcp (Bearer token in tokens.txt)"

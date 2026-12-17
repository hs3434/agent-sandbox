#!/bin/sh
# agent-sandbox installer — binary path.
#
# Detects platform, downloads the latest release binary from GitHub,
# installs to a PATH dir, writes a sandbox.yaml skeleton, and optionally
# wires a systemd service. POSIX sh — no bash dependency.
#
# Usage:
#   curl -fsSL <raw-url>/scripts/install.sh | sh          # latest, default dir
#   install.sh --version v0.2.0 --bin-dir ~/.local/bin     # pinned
#   install.sh --no-service                                 # skip systemd ask
set -eu

REPO="hs3434/agent-sandbox"
VERSION=""
BIN_DIR=""
WORK_DIR="$HOME/.sandboxd"
NO_SERVICE=false

while [ $# -gt 0 ]; do
    case "$1" in
        --version) VERSION="$2"; shift 2 ;;
        --bin-dir) BIN_DIR="$2"; shift 2 ;;
        --work-dir) WORK_DIR="$2"; shift 2 ;;
        --no-service) NO_SERVICE=true; shift ;;
        *) echo "unknown flag: $1" >&2; exit 2 ;;
    esac
done

say() { printf '\033[1;32m==>\033[0m %s\n' "$1"; }
die() { printf '\033[1;31merror:\033[0m %s\n' "$1" >&2; exit 1; }

# --- platform detection (goreleaser matrix: linux/windows × amd64/arm64) ---
os=$(uname -s)
arch=$(uname -m)
case "$os" in
    Linux) os_name="linux" ;;
    *) die "unsupported os: $os (this installer covers linux; windows: download the zip from the release page)" ;;
esac
case "$arch" in
    x86_64|amd64) arch_name="amd64" ;;
    aarch64|arm64) arch_name="arm64" ;;
    *) die "unsupported arch: $arch" ;;
esac
say "platform: ${os_name}/${arch_name}"

# --- resolve latest version unless pinned ---
if [ -z "$VERSION" ]; then
    say "resolving latest release..."
    VERSION=$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" \
        | grep -o '"tag_name": *"[^"]*"' | head -1 | cut -d'"' -f4)
    [ -n "$VERSION" ] || die "cannot resolve latest release (network? rate limit? pin with --version)"
fi
say "version: ${VERSION}"

# --- download & install ---
[ -n "$BIN_DIR" ] || BIN_DIR="$HOME/.local/bin"
mkdir -p "$BIN_DIR" "$WORK_DIR"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

archive="agent-sandbox_${VERSION}_${os_name}_${arch_name}.tar.gz"
url="https://github.com/${REPO}/releases/download/${VERSION}/${archive}"
say "downloading ${url}"
curl -fsSL "$url" -o "$tmp/a.tgz" || die "download failed"

tar xzf "$tmp/a.tgz" -C "$tmp" sandboxd
install -m 755 "$tmp/sandboxd" "$BIN_DIR/sandboxd"
say "installed: ${BIN_DIR}/sandboxd $(${BIN_DIR}/sandboxd -version 2>/dev/null | cut -d' ' -f2)"

case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) say "NOTE: ${BIN_DIR} is not on PATH — add it to your shell profile" ;;
esac

# --- sandbox.yaml skeleton (idempotent — never overwrite) ---
if [ -f "$WORK_DIR/sandbox.yaml" ]; then
    say "config exists: ${WORK_DIR}/sandbox.yaml (kept)"
else
    cat > "$WORK_DIR/sandbox.yaml" << EOF
# agent-sandbox daemon config — declare your machines; the daemon does the rest.
# Docs: https://github.com/${REPO}#部署
storage:
  work_home: ${WORK_DIR}/work

# machines:
#   my-win-box:
#     host: 192.168.1.50
#     port: 22
#     user: me
#     key: ~/.ssh/id_ed25519
#     os_type: windows
EOF
    chmod 600 "$WORK_DIR/sandbox.yaml"
    say "config skeleton: ${WORK_DIR}/sandbox.yaml (edit machines: to declare targets)"
fi
mkdir -p "$WORK_DIR/work"

# --- systemd (opt-out) ---
if [ "$NO_SERVICE" = true ]; then
    say "service skipped (--no-service); run manually:"
    say "  ${BIN_DIR}/sandboxd -config ${WORK_DIR}/sandbox.yaml -http 127.0.0.1:8011"
elif command -v systemctl >/dev/null 2>&1 && [ -n "${SYSTEMD_RUN:-$([ -d /run/systemd/system ] && echo yes)}" ]; then
    say "installing systemd user service..."
    unit_dir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
    mkdir -p "$unit_dir"
    cat > "$unit_dir/sandboxd.service" << EOF
[Unit]
Description=agent-sandbox daemon
After=network-online.target

[Service]
ExecStart=${BIN_DIR}/sandboxd -config ${WORK_DIR}/sandbox.yaml -http 127.0.0.1:8011
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
EOF
    systemctl --user daemon-reload
    systemctl --user enable --now sandboxd.service 2>/dev/null \
        && say "service: systemctl --user status sandboxd" \
        || say "service written but not started (no user bus?) — start with: systemctl --user start sandboxd"
else
    say "no systemd — run manually: ${BIN_DIR}/sandboxd -config ${WORK_DIR}/sandbox.yaml -http 127.0.0.1:8011"
fi

say "done. next:"
say "  1. edit ${WORK_DIR}/sandbox.yaml — declare your machines"
say "  2. verify: curl -s 127.0.0.1:8011/health"
say "  3. point your MCP client at http://127.0.0.1:8011/mcp (or use stdio)"

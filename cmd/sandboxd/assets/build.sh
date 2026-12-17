#!/bin/bash
# Rebuild the embedded companion server binaries + their sha256 manifest.
# Run from repo root: bash cmd/sandboxd/assets/build.sh
# The daemon embeds these at compile time — a stale manifest ships stale servers.
set -euo pipefail
cd "$(dirname "$0")/../../.."   # repo root
GO=${GO:-go}
command -v "$GO" >/dev/null || GO=/tmp/opencode/go/bin/go
OUT=cmd/sandboxd/assets
mkdir -p "$OUT"
GOOS=linux   GOARCH=amd64 "$GO" build -o "$OUT/sandboxd-server-linux"   ./cmd/sandboxd-server
# -H windowsgui: no console subsystem — schtasks interactive launches and
# async-child consoles would otherwise flash a visible window on the user's
# desktop every keepalive retry (observed live on win-build). The GUI
# subsystem has no stdout/stderr, so the daemon logs to its own file (main.go
# windows branch); deploy.go no longer redirects windows stdout.
GOOS=windows GOARCH=amd64 "$GO" build -ldflags "-H windowsgui" -o "$OUT/sandboxd-server-windows" ./cmd/sandboxd-server
"$GO" run ./cmd/sandboxd/assets/gen > "$OUT/manifest.json" 2>/dev/null || true
# manifest written by gen (below) — sha256 + size per artifact

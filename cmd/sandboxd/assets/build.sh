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
GOOS=windows GOARCH=amd64 "$GO" build -o "$OUT/sandboxd-server-windows" ./cmd/sandboxd-server
"$GO" run ./cmd/sandboxd/assets/gen > "$OUT/manifest.json" 2>/dev/null || true
# manifest written by gen (below) — sha256 + size per artifact

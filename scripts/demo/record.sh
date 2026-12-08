#!/usr/bin/env bash
# Regenerates docs/demo.gif. See docs/demo.md, "Recording the GIF".
#
#   scripts/demo/record.sh                 capture a new transcript with claude -p, then record
#   scripts/demo/record.sh --replay-only   record from the committed docs/demo-transcript.json
#
# Needs Go and Docker; capturing also needs a logged-in Claude Code (`claude`).
set -euo pipefail
cd "$(dirname "$0")/../.."

VHS_IMAGE="ghcr.io/charmbracelet/vhs:v0.10.0@sha256:e88ed3faa06183a197fd44ded83e706098d9e4038b72da94bcdb9cb9b67e3527"

capture=1
case "${1:-}" in
  "") ;;
  --replay-only) capture=0 ;;
  *) echo "usage: $0 [--replay-only]" >&2; exit 2 ;;
esac

mkdir -p bin
if ((capture)); then
  exe="$(go env GOEXE)"
  go build -o "bin/postgres-mcp-go$exe" ./cmd/postgres-mcp-go
  docker compose down # the next start re-seeds the demo data, so the answers match docs/demo.md
  docker compose up -d --wait
  # The read-only role, as the server refuses to start as a superuser.
  go run ./scripts/demo capture -server "bin/postgres-mcp-go$exe" \
    -database-url "postgres://mcp_reader:mcp_reader@localhost:${PGMCP_DEMO_PORT:-55432}/pgmcp_demo?sslmode=disable" \
    -out docs/demo-transcript.json
fi

# The replay runs inside the VHS container, so build it for the Docker host.
GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" CGO_ENABLED=0 \
  go build -o bin/demo-replay ./scripts/demo

# Git Bash on Windows needs a Windows path for the bind mount and no MSYS path conversion.
repo="$(pwd -W 2>/dev/null || pwd)"
MSYS_NO_PATHCONV=1 docker run --rm -v "$repo:/vhs" "$VHS_IMAGE" docs/demo.tape
ls -l docs/demo.gif

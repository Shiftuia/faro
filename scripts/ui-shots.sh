#!/usr/bin/env bash
# Photographs faro's UI with the headless browser of the Go toolchain image: the owner screen, a running task's
# page and the work types at 1280x800, 1600x900 (the HQ iframe) and 2560x1400, over a deterministic seeded state.
# Offline; not part of `make check`. Prints the PNG paths, one per line; every log goes to stderr.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
out="${TMPDIR:-/tmp}/ui-shots"
# The seeded state's Unix socket path must stay short, so the scratch directory sits right under $TMPDIR.
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

go build -buildvcs=false -o "$work/faro" ./cmd/faro >&2
go build -buildvcs=false -o "$work/uishots" ./cmd/uishots >&2
# The token line is the one the runner adapter requires of an account's token file; the fixture's is no secret.
"$work/uishots" -faro "$work/faro" -work "$work" -out "$out" \
  -token-line "CLAUDE_CODE_OAUTH_TOKEN=fixture-not-a-secret"

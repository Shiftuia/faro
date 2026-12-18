#!/bin/sh
# Smoke test run by the image build on the image's final PATH: every command video-studio's gate starts must
# resolve, and openspec must run (worker/check.go spawns it by name).
set -eu
for cmd in openspec hyperframes ffmpeg go bash; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
        echo "smoke: $cmd is not on PATH" >&2
        exit 1
    fi
done
openspec --version

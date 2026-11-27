#!/usr/bin/env bash
set -euo pipefail

gen_out="$(make -s contracts 2>&1)"
if [[ -n "$gen_out" ]]; then
  printf '%s\n' "$gen_out" >&2
  echo "FAIL: make contracts produced warnings or unexpected output" >&2
  exit 1
fi
git diff --exit-code contract/ contracts/wire/

go vet ./...
golangci-lint run
go-arch-lint check
CGO_ENABLED=0 go test ./...

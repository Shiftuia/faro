#!/usr/bin/env bash
set -euo pipefail

# go install puts golangci-lint and go-arch-lint here; a non-login shell on macOS does not have it in PATH.
PATH="$(go env GOPATH)/bin:$PATH"

# Tests that put a fake container runtime alone on PATH still need the real gitleaks; resolve it while PATH is whole
# (the toolchain image keeps it in /usr/local/bin, outside its HOME's bin).
if [[ -z "${FARO_TEST_GITLEAKS:-}" ]] && gitleaks_path="$(command -v gitleaks)"; then
  export FARO_TEST_GITLEAKS="$gitleaks_path"
fi

# Fill the module cache first, so the gate works from a cold one. A download during generation would count as
# generator output, and tests that run go with GOPROXY=off cannot download at all.
go mod download
# One such test builds the pinned hostres daemon (Linux only) from that module's own graph and checksums, which
# reaches dependencies that Faro's graph does not.
hostres_dir="$(go list -m -f '{{.Dir}}' github.com/Shiftuia/hostres)"
GOOS=linux CGO_ENABLED=0 GOWORK=off go -C "$hostres_dir" list -mod=readonly -buildvcs=false -deps ./cmd/hostres >/dev/null

generated_paths=(contract/ core/task/envelope_validator_gen.go)
# Compare the worktree before and after generation so fresh unstaged outputs can pass.
before="$(git diff --no-ext-diff --no-textconv --binary -- "${generated_paths[@]}")"
if ! gen_out="$(make -s contracts 2>&1)" || [[ -n "$gen_out" ]]; then
  printf '%s\n' "$gen_out" >&2
  echo "FAIL: make contracts failed or produced unexpected output" >&2
  exit 1
fi
after="$(git diff --exit-code --no-ext-diff --no-textconv --binary -- "${generated_paths[@]}")" || [[ $? -eq 1 ]]
if [[ "$before" != "$after" ]]; then
  echo "FAIL: make contracts changed tracked generated outputs" >&2
  exit 1
fi
untracked="$(git ls-files --others -- contract/ core/task/ ':!*_test.go')"
if [[ -n "$untracked" ]]; then
  printf '%s\n' "$untracked" >&2
  echo "FAIL: make contracts produced untracked outputs" >&2
  exit 1
fi

# store/internal/sqlcgen is the pinned sqlc's output for db/queries: a hand edit or a stale binding is drift.
sqlc_version=v1.31.1
if [[ "$(sqlc version 2>&1)" != "$sqlc_version" ]]; then
  echo "FAIL: sqlc $sqlc_version is required on PATH" >&2
  exit 1
fi
sqlc diff

# Bare, so it matches both the Go-installed "v1.19.3" and the release binary's own "1.19.3" (GoReleaser's
# .Version strips the leading v, and the CLI prints that unchanged).
go_arch_lint_version=1.19.3
if [[ "$(go-arch-lint version 2>&1)" != *"$go_arch_lint_version"* ]]; then
  echo "FAIL: go-arch-lint v$go_arch_lint_version is required on PATH" >&2
  exit 1
fi

DOCCHECK_VERSION=v3.1.0

# Documentation rules (allowlist, budgets, references, ids, named tests, comment rules, invariant coverage),
# plus every open change previewed: archived in a scratch copy and checked, so a delta that would break the
# specs fails here and not at its merge.
GOPRIVATE='github.com/Shiftuia/*' go run "github.com/Shiftuia/doccheck/v3@$DOCCHECK_VERSION"

go vet ./...
# The owner develops on macOS: every package, tests included, also type-checks and vets for darwin/arm64, so a
# syscall field whose width differs there (unix.Stat_t.Mode is uint16 on darwin) fails here, not on a laptop.
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./...
# Only the sqlc output may leave (*sql.Rows).Close unchecked. Path exclusions in golangci-lint are regular
# expressions (NFR-19), so that package gets its own config and every other package keeps the strict one.
sqlcgen=github.com/Shiftuia/faro/store/internal/sqlcgen
lint_list="$(go list -f "{{if ne .ImportPath \"$sqlcgen\"}}{{.Dir}}{{end}}" ./...)"
# A read loop instead of mapfile, which bash 3.2 (the macOS /bin/bash) lacks.
lint_dirs=()
while IFS= read -r dir; do
  [[ -n "$dir" ]] && lint_dirs+=("$dir")
done <<< "$lint_list"
golangci-lint run "${lint_dirs[@]}"
golangci-lint run --config .golangci.sqlcgen.yml ./store/internal/sqlcgen
go-arch-lint check
# Go's default 10m per-package timeout kills the slow acceptance packages (step10, deploy) on a loaded host; 30m fits
# inside the check budget (faro-contract.toml dev.check timeout_s).
CGO_ENABLED=0 go test -timeout 30m ./...
# Drift past the hostres pin is a skip, not a failure; print its DRIFT line so it is not silent (K-8).
if ! drift_out="$(CGO_ENABLED=0 go test -count=1 -v -run '^TestHostresCheckoutDrift$' ./acceptance/step1/)"; then
  printf '%s\n' "$drift_out" >&2
  exit 1
fi
grep -F 'DRIFT' <<< "$drift_out" || true

#!/usr/bin/env bash
set -euo pipefail

generated_paths=(contract/ contracts/wire/ core/task/research_constraints_gen.go)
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
untracked="$(git ls-files --others -- contract/ contracts/wire/ core/task/ ':!*_test.go')"
if [[ -n "$untracked" ]]; then
  printf '%s\n' "$untracked" >&2
  echo "FAIL: make contracts produced untracked outputs" >&2
  exit 1
fi

# Docs cleanup gates: no archive references in live docs, and <= 4096 bytes for one-page docs.
for doc in docs/SPEC.md docs/ARCHITECTURE.md docs/INVARIANTS.md AGENTS.md; do
  if [[ ! -f "$doc" ]]; then
    echo "FAIL: missing required doc $doc" >&2
    exit 1
  fi
  if grep -Fq "docs/archive" "$doc"; then
    echo "FAIL: $doc must not reference docs/archive/" >&2
    exit 1
  fi
  if [[ "$doc" == docs/* ]] && grep -Fq "(archive/" "$doc"; then
    echo "FAIL: $doc must not link to archive/" >&2
    exit 1
  fi
done
for onepage in docs/INVARIANTS.md AGENTS.md; do
  size="$(wc -c < "$onepage")"
  if (( size > 4096 )); then
    echo "FAIL: $onepage is ${size} bytes (max 4096)" >&2
    exit 1
  fi
done

go vet ./...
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
CGO_ENABLED=0 go test ./...
# Drift past the hostres pin is a skip, not a failure; print its DRIFT line so it is not silent (K-8).
if ! drift_out="$(CGO_ENABLED=0 go test -count=1 -v -run '^TestHostresCheckoutDrift$' ./acceptance/step1/)"; then
  printf '%s\n' "$drift_out" >&2
  exit 1
fi
grep -F 'DRIFT' <<< "$drift_out" || true

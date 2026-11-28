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

go vet ./...
golangci-lint run
go-arch-lint check
CGO_ENABLED=0 go test ./...

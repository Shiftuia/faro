> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3b: implement `0003-core-task` (implementation run)

You implement faro Ф3 step 3 (`docs/phase-3-slice.md`, row 3). The acceptance tests are in `acceptance/step3/`, written in a separate run. **Do not edit `acceptance/`.** If a test looks wrong, give the evidence in `questions` and implement everything else.

Work on branch **`f3-step3`** in this worktree. Commit and push only that branch.

## Read first
- `acceptance/step3/README.md`. This is the interface and the pinned behaviour: transition table, rejection precedence, retry ladder, gates, lease settle rule.
- `acceptance/step3/REPORT.md` and its questions. **The orchestrator accepted all of their defaults**: the `worktype` package lives outside core, the ladder is read as stated, a terminal view is kept, and an unknown input returns an error.
- `docs/adr/0001`–`0005`, `docs/PROJECT_SPEC.md`, `specs/0001-module-contracts.md`.
- `acceptance/step1/`. Its source rules bind core: purity, the `time` allowlist, no `fmt` or `encoding/json`, no `regexp`.

## Deliver
- `core/task`, `core/graph`, and the `worktype` package (no IO; it may import `contract` and `contract/decode`). Add `worktype` to ADR-0001 §1 and to `.go-arch-lint.yml`.
- **Contract gap:** add an optional `answer.extend_budget_s` to `gate.v1`, using the same bounds as `inputs.extend_budget_s`. Regenerate, and add a valid example and an invalid one.
- `specs/0003-core-task.md`: one page with numbered acceptance criteria.
- Pure means pure: the core gets time and ids as inputs; core output never depends on map iteration order; errors use `errors` and `strconv`.

## Rules
Go only. No regex. `make check` three times in a row, after `go clean -testcache`.

## Acceptance
- **AC-1:** three green runs; show the tails.
- **AC-2:** `git diff --stat $(cat BASE)..HEAD -- acceptance/` is empty. BASE is this brief's commit.
- **AC-3:** pushed on `f3-step3`.

# 0013 Acceptance first, cross-family roles

## Context
Code reviewed only by its own model family repeated the same blind spots, and implementers who could edit the tests weakened them.

## Decision
Each step starts from a brief with numbered acceptance criteria. A separate run authors the acceptance tests; the implementing run never edits `acceptance/` and reports a wrong test with evidence. Before implementation a reviewer of another family audits spec and tests (the spec-and-tests gate): inconsistent variants, null cases, schema boundaries, before-state oracles and no-aliasing checks. Tests and code are written by different model families, and nobody reviews code their own family wrote. Contracts and DDL land before logic. Acceptance and implementation commit on the step branch and merge to `main` together; parallel runs use separate git worktrees.

Roles. Baseline: Opus writes acceptance tests, Gemini writes code, Opus or Codex reviews across families, Sonnet does mechanical edits. Until 2026-12-03, to spare Claude quota: Codex writes tests and reviews, Gemini runs the spec-and-tests gate and writes code. On 2026-12-03 the baseline returns unless the plan's ledger records another assignment. When Gemini is unavailable, Codex may write the code only of a step whose tests another family wrote; that step's spec-and-tests gate and code review then go to a family other than Codex (Opus), so no family tests or reviews its own code.

## Consequences
A test defect is fixed by a new acceptance run, never by the implementer. The Gemini fallback can need an Opus run inside the quota window.

## Status
Active

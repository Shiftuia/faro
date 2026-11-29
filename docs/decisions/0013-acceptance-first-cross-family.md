# 0013 Acceptance first, cross-family roles

## Context
Code reviewed only by its own model family repeated the same blind spots, and implementers who could edit the tests weakened them.

## Decision
Each step starts from a brief with numbered acceptance criteria. A separate run authors the acceptance tests; the implementing run never edits `acceptance/` and reports a wrong test with evidence. Before implementation a reviewer of another family audits spec and tests (the spec-and-tests gate): inconsistent variants, null cases, schema boundaries, before-state oracles and no-aliasing checks. Tests and code are written by different model families, and nobody reviews code their own family wrote. Contracts and DDL land before logic. Acceptance and implementation commit on the step branch and merge to `main` together; parallel runs use separate git worktrees. Until 2026-12-03 Codex authors tests and reviews and Gemini implements; then the baseline returns (Opus tests, Gemini code, cross-family reviews).

## Consequences
A test defect is fixed by a new acceptance run, never by the implementer.

## Status
Active

> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§5 and docs/status.md.

<!-- Round-2 verification of H2e by Codex gpt-6.2-sol (sasha), 28.11: accept. -->

## H2 round 2 of 2 · `f3-hardening` at `13589d9`

1. **Finding 1 — Closed.** With a 120-second run and zero invocations, the old `TaskTotals` returned no rows. HEAD returns 120 seconds, zero token counts, and `NULL` cost. A mixed-run probe also preserved each invocation’s exact cost. Every row carries the same task-wide runtime, so the step 12 reader must take it once. There is no reader yet. [Query](db/queries/read_api.sql:42) · [Acceptance test](acceptance/h2/queue_test.go:18)
2. **Finding 2 — Closed.** A missing role now makes `task.Apply` return an error and emit no command. Configured roles still clamp permissions to their ceiling. [Implementation](core/task/apply.go:824) · [Acceptance test](acceptance/h2/core_test.go:318)
3. **Finding 3 — Not closed in core. The plan’s exception applies.** The existing step 3 fixture admits `claude-team` against a config that only defines `claude-max`. That admission still emits `account_home: ""`. X-16 records the counterexample, and status assigns account validation to steps 4–5. The simplest core fix is to configure `claude-team` in the fixture, then make the lookup return an error on a miss. [Fixture](acceptance/step3/review0013_test.go:79) · [X-16](docs/exotic-failures.md:22) · [Status](docs/status.md:47)
4. **Finding 4 — Closed at the acceptance gate.** `wireDiff` allows a dropped length keyword only at a path backed by a `BoundRef` and carrying a wire description. The regression test exercises both keywords on the unbacked `title` field. [Acceptance gate and test](acceptance/step1/schema_rules_test.go:552)

No new realistic blocker, major defect, or silent corruption found. The SQLite probes passed in memory, and `git diff --check` passed. The three `make check` runs remain unverified in this review because the target rewrites generated files. The workspace stayed clean.

**Accept.**
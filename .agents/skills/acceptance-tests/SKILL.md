---
name: acceptance-tests
description: Use when writing, amending, running or debugging the acceptance tests under acceptance/, their fixtures, fakes and virtual clock, or when a test comment cites a step's acceptance criterion, rule number or pinned semantics.
---
# Acceptance tests

`acceptance/<step>/` defines "done" for each delivery step and stays as regression tests; the directory keeps its step name after the step ships. Their author is separate from the implementer (ADR 0013): an implementing run never edits `acceptance/`; if a test looks wrong it reports the evidence in the step result's `questions`. A test comment "AC-n", "rule n" or "pinned" refers to that step's reference file:

| Suite | Covers | Reference |
|---|---|---|
| `acceptance/step1` | module, lint, codegen, strict decoders, schema rules, hostres pin | `references/step1.md` |
| `acceptance/step2` | offline runner fixtures and provenance | `acceptance/step2/README.md` |
| `acceptance/step3` | `core/task`, `core/graph`, `worktype`; rules 1–10; K-6 | `references/step3.md` |
| `acceptance/h2` | pre-step-4 hardening (contracts, core and SQL) | `references/h2.md` |
| `acceptance/step4` | `core/queue`, `core/ops`, `notify`, derived ids | `references/step4.md` |
| `acceptance/step5` | store, sqlc, config, startup integrity, roles | `references/step5.md` |
| `acceptance/kfix` | minor defects K-3 to K-9 | `references/kfix.md` |
| `acceptance/step6` | engine loop, dispatch, write API, intake | `references/step6.md` |
| `acceptance/step7` | the hostres adapter: sessions, submit, watcher, reset, SSE | `references/step7.md` |
| `acceptance/boundary` | broker port boundary: vocabulary, package graph, fake broker, gate actors, escalation | `references/boundary.md` |
| `acceptance/step8` | the worker: recovery, cancel, capacity loss, ambiguous unit starts, launcher exits | `acceptance/step8/README.md` |
| `acceptance/step10b` | production Linux composition, image, Unix broker and H5 gate | `references/step10b.md` |
| `acceptance/step12` | the read API, matched broker wait, decimal sums, R-1, the read CLI | `references/step12.md` |

## Running
- `make check` runs everything (`CGO_ENABLED=0 go test ./...` included). Use `GOFLAGS=-count=1` to defeat the cache and a short `TMPDIR`.
- `go test -short ./acceptance/...` skips the slow regeneration and lint-fixture tests and runs fewer property seeds.
- `go test ./acceptance/step3/ -run 'TestRandomSequences/seed=17'` replays one property seed.
- `HOSTRES_CHECKOUT=/path/to/hostres go test -run TestHostresCheckoutDrift ./acceptance/step1/` compares a local hostres checkout (default `~/dev/hostres`; read-only).
- One check level. Warn (never fail) above 60 s per package or 3 min in total, record the wall time in the step report, and reconsider splitting the suite only past 3 min.

## Harness rules
- No network, no regex, no real clock outcome. Time is the input's `ts` in pure tests, an injected `now` in store and engine tests, and Go's virtual clock (`testing/synctest`) where goroutines wait.
- SQLite is file-backed WAL with foreign keys on, migrated by the real migration; a second, independent pool observes committed state ("the peer").
- Read/apply boundaries are probed at the real boundary in both commit orders: SQLite commit, row-change and authorizer hooks, the engine's `afterRead` observer, held HTTP requests and bodies in the fake broker transport. A probe that only runs sequentially does not count (ADR 0001).
- Every git-creating test isolates git: `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, `core.hooksPath=/dev/null`, through one shared helper.
- Fixtures come from `contracts/examples/` and `config/work-types/` through the one builder `acceptance/internal/shipped` (`Instance`, `WorkType`, `WorkTypes`, `WorkTypesDir`, and `Remotes` for a worker's declared remotes); derive a variant in the test instead of keeping a copy, so a data change touches only the shipped file. Results and records are validated against their schemas; oracles compute the expected state from the before-state and the input.
- Real workloads and real systemd (agent CLIs, transient units, a broker's launcher against a real broker) run only under the `realproc` build tag (steps 10 and 14). Ordinary acceptance tests may launch `git` and other local tooling subprocesses, including a private slots broker on Linux. Isolate git as NFR-8 requires.

## Fakes, time and budget
- A fake of an external protocol replays a capture recorded from the real producer; the brief names the capture command (NFR-8). Hand-built protocol fakes in older suites predate this rule.
- Drive simulated time and wait on committed outcomes; wall time is only a liveness bound through one shared helper. forbidigo bans `time.Sleep`: a synctest suite moves its virtual clock through its package's `advance` helper, and a real-time bound on a real process carries a `//nolint:forbidigo` reason.
- Name tests by observable behaviour and test that behaviour directly; never assert documentation text.
- Keep test code proportionate to the code it covers, and add a structural test only for a failure class that recurs.

## Writing a new step's tests
- Start from the brief's numbered acceptance criteria; write tests that fail until the code exists and compile them against a stub of the public API in a scratch module under `$TMPDIR`.
- Pin negative inputs (inconsistent variants, null cases, schema boundaries), a before-state oracle and a no-aliasing check (ADR 0013). Prefer observing through the API, the database and existing ports over new seams.
- Cite in each test's doc comment the criterion it pins (`AC-n`, a scenario id) and, where it proves one, the invariant (`// INV-n`).
- Add the step's criteria and pinned rules to a new reference file here and keep `acceptance/<step>/README.md` short.

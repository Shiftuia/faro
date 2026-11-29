# Spec 0007: Hostres Leases (`0007-leases`)

- **Phase / Step:** Ф3 step 7 (`docs/ARCHITECTURE.md §8` row 7)
- **References:** [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md) §1, §5; [docs/SPEC.md](../docs/SPEC.md) §5 (FR-40, FR-41, FR-93, FR-99, FR-101, FR-104, FR-108; `L-8`, `R-9`); [docs/INVARIANTS.md](../docs/INVARIANTS.md) (hostres contract and consumer rules); [docs/status.md](../docs/status.md) Next items 1–2; `acceptance/step7/README.md`
- **Kill metric / date:** 100% pass of `acceptance/step7` and `make check` across 3 consecutive runs after `go clean -testcache` by 2026-12-05.

## Scope
Implement the `leases` package (sessions file, session heartbeat, submit reconciliation, lease watcher, history reset, event subscriber), the engine reads and fenced writes it needs, and the step-6 leftover, without modifying `acceptance/`. Not in scope: the worker, `hostres exec`, a `cmd/faro` process (including the Unix-socket transport), health checks, and live `hostres_wait` samples for the read API.

## Key Decisions
| area | decision |
|---|---|
| boundary | `leases.State` is the port. Its parameter and row types are hand-written in `contract`, so `engine` satisfies it without importing `leases` (D-128). |
| transactions | The engine owns every transaction. Intent changes, lease observations, cursor advances and session retirement compare the facts the caller observed (history generation, previous intent, previous instance) inside one `BEGIN IMMEDIATE` transaction (D-113). |
| one watcher | Only the watcher polls a recorded lease. A start waiting on a queued lease reads the stored view. |
| supervisor | One loop reads the cursor and `OpenLeases` after each local change and once a second. A new `history_gen` cancels the pollers and the subscriber of the old one. |
| rollback (7e) | A rollback loses every lease and intent in one engine transaction and abandons every session (D-132, `0007e-history-reset.md`). |
| reset boundaries (7f) | Startup refuses another schema, a reset cancels admitted requests, and a lower `rev` is compared with the stored view's instance (D-133, D-134, `0007f-reset-boundaries.md`). |
| alerts | `hostres_unreachable` and `hostres_contract` are keyed by stage-run id (D-129); `hostres_history_reset` by host and generation (D-132). |
| schema | Step 7e adds the `hostres_history_reset` alert kind to `0001_init.sql`. Every advance first runs the rebind query, fenced on the observed `(instance_id, seq)`, in its transaction. |
| confirmed answers (7d) | One rule for handoff, release and rejection: only a confirmed, current answer decides (D-131, review 0030). |

## Acceptance Criteria
`AC-1`–`AC-6` are defined in [`acceptance/step7/README.md`](../acceptance/step7/README.md); its AC-5 refers to [`0007e-history-reset.md`](0007e-history-reset.md), which supersedes the reset and rescan cases, including those of review 0030.

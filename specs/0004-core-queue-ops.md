# Spec 0004: Pure Queue Evaluator, Ops Aggregate, and Notification Builder (`0004-core-queue-ops`)

- **Phase / Step:** Ф3 step 4 (`docs/ARCHITECTURE.md §8` row 4)
- **References:** [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md) §1, §3–§4, §8; [docs/SPEC.md](../docs/SPEC.md) (FR-22, FR-23, FR-25, FR-26, FR-27, FR-31, FR-34, FR-66, FR-68, FR-76, FR-81, FR-84, FR-91, FR-105; NFR-4, NFR-6, NFR-7, NFR-8, NFR-10, NFR-12, NFR-19); `acceptance/step4/README.md`
- **Kill metric / date:** Zero nondeterministic replay diffs and 100% pass of `acceptance/step4` (28 tests) and `make check` across 3 consecutive cold-cache runs by 2026-12-05.

## Scope
Implement the pure step-4 packages — `core/ops` (`Apply`), `core/queue` (`Evaluate`), and `notify` (`For`) — plus the deterministic `engine.NewDerivedIDs` UUIDv7 source outside `core/`, and register them in `.go-arch-lint.yml`, without modifying `acceptance/`.

## Key Decisions
| area | decision |
|---|---|
| `core/ops` | Pure `Apply(State, task.Input, *CommandPayloadRunMaintenance, Config, IDSource) (Output, error)` over `switch.set`, `alert.raised`, `alert.cleared`, and `command.finished`. Deep-copies state, validates enums/bounds/text (D-107), enforces `R-11` switch expiry fence (`expires_set_seq` + active `expires_at <= ts`), rejects switch replacements predating the active row's `created_at` (`invalid_transition`), enforces open-alert `(kind, subject)` uniqueness, and emits one successor `run_maintenance` (`not_before = ts + interval`) for `trigger = schedule` completions regardless of `ok` (D-118). |
| `core/queue` | Pure `Evaluate(Snapshot) (*Decision, WaitMap, error)` with zero clock or map-order dependence (including sorted run-ID validation). Ranks switch expiries, due stopping gate defaults (`AutoDefaultOptionCancel` from `GateKindTable`), and unified work items by `(effectivePriority, EnqueueSeq, CreatedSeq, ID)` with aging stopping at `p2`. Enforces global `pause` on claims only (FR-76), `agent_slots` override (`0..64` / `null`) on claims and `execute` runs while allowing `deliver` runs without consuming slots (FR-23), repo leases on `deliver` (FR-25), pinned and unpinned FR-31/FR-34 routing failing closed on missing/disabled retry pins, nil-route waiting execute backoffs, and tied-specificity ambiguous routing rows (X-16, D-123), and durable FR-91 wait splits (`paused_s`, `retry_backoff_s`, `contention_s`). |
| `notify` | Pure `For(in, derived, target, nextID) []CommandRecord` importing `contract` only. Emits `send_notification` commands using `in.Ts`, `in.ID`, and the shared `nextID` cursor for accepted `alert.raised`/`alert.cleared`, `hostres.event_imported`, `switch.set(cause=expired)`, and derived `gate.opened`; emits nothing when `target == ""`, on operator switches, or on rejected inputs. |
| `engine` | Deterministic `NewDerivedIDs(inputID, inputTS)` UUIDv7 cursor outside `core/` encoding `inputTS` in 48-bit Unix ms and filling `rand_a`/`rand_b` with the first 74 bits of `SHA-256(inputID_bytes || uint64_be(cursor))` (FR-27). |

## Acceptance Criteria
- **AC-1 (FR-22, FR-26, FR-27):** Claims and waiting agent runs compete by effective priority then `enqueue_seq`; aging stops at `p2`; shuffled map insertion orders yield byte-identical decisions and waits.
- **AC-2 (FR-23, FR-25, FR-26, FR-31, FR-34):** Full accounts and held vault repo leases block their waiters; unpinned execute uses role default or most specific matching routing row; pinned retries retain route identity; every emitted wait satisfies `api-read.v1`.
- **AC-3 (FR-23, H-3):** `agent_slots` accepts `0..64` (and `null`) and `pause` accepts `0..1`, rejecting out-of-range values; claims and execute runs resume only below effective slots; `deliver` proceeds during drain-down without consuming an agent slot.
- **AC-4 (FR-76, D-114):** Active `pause` blocks queued claims with a `paused` wait while waiting execute runs may still admit.
- **AC-5 (X-16, D-123):** `Evaluate` refuses a missing or disabled retry pin even with an enabled spare account for the same CLI.
- **AC-6 (R-8, R-10):** Due failure gate defaults to `cancel`; elapsed retry behind busy account yields no spurious decision and preserves full backoff/contention split on later admission; free account admits retry at or after `retry_after`.
- **AC-7 (H-6, D-118):** Successful and failed scheduled `gc`/`backup` completions emit one successor anchored at `command.finished.ts`; ad-hoc maintenance and `send_notification` completions emit no successor.
- **AC-8 (H-4, D-107):** Switch reasons and alert subjects accept ordinary Unicode and reject NUL and disallowed control characters before mutating state.
- **AC-9 (R-11, V-7):** Switch expiry requires active matching `expires_set_seq` and `ts >= expires_at`; due expiry restores default and notifies via `notify.For`.
- **AC-10 (FR-91):** Claims attribute overlap with historical pause intervals to `paused_s`; stage admissions attribute `0` to `paused_s`.
- **AC-11 (FR-66, R-8):** Gates without an applicable stopping deadline stay open (and dated non-stopping defaults are refused).
- **AC-12 (FR-27, FR-68):** Open alerts are unique by `(kind, subject)`; clearing requires an open alert ID; gate openings, accepted alerts, imported hostres events, and switch expiries notify configured targets sharing the aggregate ID cursor; operator switches, rejections, and empty targets emit nothing.

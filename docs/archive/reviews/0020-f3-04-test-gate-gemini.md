> Historical, not authoritative. Step-4 cross-family test gate by Gemini 4 Neon, 28.11.

<!-- Step-4 independent Gemini test gate (D-096, D-106), 2026-11-28 -->

# Step-4 Cross-Family Test Gate (Gemini Sign-Off)

Reviewed `acceptance/step4/` on `f3-step4` at `faf5867` (diff over `bc17f74`, closing `docs/reviews/0019-f3-04a-test-gate.md` via `plan/f3-04b-tests-fix.md`). Read-only review; only `gate.md` written. `git diff --check` is clean across `acceptance/step4/` (one unrelated trailing-whitespace line in `plan/f3-04b-tests-fix.md:13`).

## Answers

1. **Are the 0019 items closed?**
   - **Item 1 (AC-5 vs D-123):** Closed. `account_disabled` wait is gone; `TestX16DisabledAndMissingRetryPin` (`queue_test.go:228-247`) requires `Evaluate` to fail closed (`err != nil`, `d == nil`) on both missing and disabled retry pins even with an enabled spare, and `README.md:21` records the Step 5 startup obligation.
   - **Item 2 (over-wide stub API):** Partially closed. The open-maintenance map on `ops.State`, the `core/task` dependency on `notify.For`, and the synthetic `hostres` deliver target are fixed. However, `core/queue.CheckIntake`, full `contract.GateRecord` in `GateDeadline`, and `EventPayloadSwitchSet` in `ops.Switch` still force more API than the behaviour or SQL queries need (Finding 5).
   - **Item 3 (R-11 independent due-time guard + slot expiry):** Closed. `ops_test.go:203-208` probes B's seq 1 ns before B is due and requires `invalid_transition`, B preserved, and 0 notifications; `TestFR23SlotExpiryRestoresConfig` (`slots_test.go:125-144`) verifies `agent_slots` expiry restores config capacity.
   - **Item 4 (scheduler determinism, free-account retry, aging, real `task.Apply`):** Mostly closed. `TestFR27DeterministicReplay` uses two eligible deliveries whose writer order disagrees with UUID order; `TestR10RetryDeadlineWithFreeAccount` probes 1 ns before and at `retry_after` with a free account; `TestFR22PriorityFIFOAndAging` adds `aging_s = 120`; `TestFR25RepoLease` feeds a real `deliver` admission into `task.Apply`. Residual: no `execute` admission is fed into `task.Apply` (leaving `Route.Source` and FR-31 routing unpinned, Finding 3).
   - **Item 5 (uncovered Step-4 behaviour + D-096 checklist):** Partially closed. Pause attribution, non-stopping gates, alert clearing, `gate.opened` replay with shared ID cursor, `64`/`65` slot bounds, and two aliasing checks were added. Residual: `hostres.event_imported`, non-notifying `notify.For` inputs, `Wait` schema validation, `pause` value bounds, duplicate/unknown alerts, and `deliver`-vs-`agent_slots` isolation remain unpinned (Findings 1–4).
   - **D-113 boundary verdicts:** Closed. R-8 and R-11 stay at Step 4, `TestFR25RepoLease` applies the first proposal, R-10 tests are renamed to match core behaviour, and Step 5/6/12/13 obligations are documented in `README.md:18-29`.

2. **Does any test contradict the specs or force more API/mechanism than needed (D-122)?**
   - **Yes (spec contradiction / tension):** `TestFR91DurablePauseAttribution` (`queue_test.go:286-319`) asserts `PausedS: 25` on `stage_run.admitted` from global `pause` intervals, even though `FR-76`, `ADR-0001 §10`, `ADR-0002 §3`, and `common.v1.json:314` define global `pause = 1` as stopping **claims only** ("running ones continue") — and `TestFR76PauseBetweenReadAndIntake` never tests that a waiting run of a running task is admitted during `pause = 1` (Finding 1).
   - **Yes (D-122 excess API):** `core/queue.CheckIntake(Snapshot, TaskSpec, matchedReplay bool)` pushes a Step 6 transactional intake concern (`ADR-0006 §1.1`, `phase-3-slice.md:54`) into `core/queue` with a full scheduler snapshot and a caller-supplied boolean; `GateDeadline` embeds full `contract.GateRecord`; `ops.Switch` embeds `EventPayloadSwitchSet` including `ExpiresSetSeq` which does not exist on `switches` (Finding 5).

3. **Can any test pass with a wrong implementation?**
   - **Yes — several realistic defects pass all 22 tests:**
     - Blocking `stage_run.admitted` during `pause = 1` (Finding 1).
     - `notify.For` omitting `hostres.event_imported`, firing on `switch.set {cause: "operator"}`, emitting invalid empty `target`, or leaving `CommandRecord` `Schema`/`CreatedAt`/`CausedByEvent`/`ID` unset (Finding 2).
     - `core/queue.Evaluate` hardcoding `Routing.Table[0].Candidates[0]` (ignoring FR-31 specificity and `role.default_model`), leaving `Route.Source == ""` (which crashes `core/task.Apply`), returning `Wait.Holders == nil` (which fails `api-read.v1` non-nullable array schema), or counting active `deliver` runs against `agent_slots` (Finding 3).
     - `core/ops.Apply` accepting `pause` value `2`/`nil` or `agent_slots` `-1` (breaking `0001_init.sql:252`), accepting duplicate open `(kind, subject)` alerts (breaking `0001_init.sql:266`) or clearing an unknown alert (emitting a bogus notification), or panicking/failing on `command.finished {kind: "send_notification"}` with `matched == nil` (Finding 4).

4. **Is the stub API in `acceptance/step4/README.md` the simplest one that fits?**
   - **Almost, except three items** (Finding 5): drop `core/queue.CheckIntake`, flatten `queue.GateDeadline` to the scalar columns of `OpenGateDeadlines`, and flatten `ops.Switch` to the columns of `SwitchRows`. `core/queue.Evaluate`, `core/ops.Apply` (reusing `core/task` envelope/command/IDSource types), and contract-only `notify.For` are otherwise clean and respect `ADR-0001 §1`.

---

## Ranked Findings

1. **High — Pause semantics contradiction (`TestFR91DurablePauseAttribution`) and unpinned running-task continuation (`TestFR76PauseBetweenReadAndIntake`).**
   - `FR-76` (`docs/PROJECT_SPEC.md:109`), `ADR-0001 §10` (`docs/adr/0001-faro-architecture.md:123`), `ADR-0002 §3` (`docs/adr/0002-task-store.md:36`), and `contracts/common.v1.json:314` state that global `pause = 1` stops task **claims** only while running tasks continue.
   - `TestFR76PauseBetweenReadAndIntake` (`acceptance/step4/queue_test.go:251-282`) puts only a queued task in `s` while `pause = 1`, so an implementation that also blocks `stage_run.admitted` during pause passes all 22 tests.
   - `TestFR91DurablePauseAttribution` (`acceptance/step4/queue_test.go:286-319`) asserts `WaitSplit{PausedS: 25, ContentionS: 25}` for `stage_run.admitted` over global `pause` intervals — attributing contention time of an active run to a switch that did not block it (and leaving `pause` vs `retry_backoff` overlap unspecified, risking `paused_s + retry_backoff_s > waited_s`).
   - **Simplest fix:** In `TestFR76PauseBetweenReadAndIntake`, include a waiting `execute` run while `pause = 1` and assert `Evaluate` admits it while the queued task keeps `paused`. In `TestFR91DurablePauseAttribution`, keep `PausedS: 25, ContentionS: 25` on `task.claimed`; for `stage_run.admitted`, assert `PausedS: 0, ContentionS: 50` (matching FR-76 in Ф3), or if literal `switches` overlap is intentionally kept per `event.v1.json:598`, add an overlapping `retry_after` case pinning `paused_s + retry_backoff_s + contention_s == waited_s`.

2. **High — `notify.For` misses `hostres.event_imported`, accepted non-notifying inputs, empty target, and `CommandRecord` envelope validation.**
   - `FR-68` (`docs/PROJECT_SPEC.md:86`) and `contracts/common.v1.json:356-363` specify four templates (`gate_opened`, `alert`, `hostres_event`, `switch_expired`). `acceptance/step4/notify_test.go` never calls `notify.For` with `hostres.event_imported` (`hostres_event`).
   - No test calls `notify.For` with an accepted `switch.set {cause: "operator"}` (an implementation ignoring `cause` passes), a rejected `alert.raised`, or `target == ""` (when `config.notify.discord == nil`, `contracts/config.v1.json:467-490`).
   - `requireNotification` (`acceptance/step4/notify_test.go:34-47`) checks `Kind` and decoded `Payload`, but never asserts `Schema == "faro.command.v1"`, non-empty `ID`, `CreatedAt == in.Ts`, `CausedByEvent == in.ID`, or `NotBefore == nil` — allowing commands that violate `0001_init.sql:46-58` to pass.
   - **Simplest fix:** Add a small table test in `notify_test.go` covering `hostres.event_imported` → `hostres_event`, accepted `switch.set {cause: "operator"}` → 0 commands, rejected `alert.raised` → 0 commands, and `target == ""` → 0 commands; assert `Schema`, `ID`, `CreatedAt`, `CausedByEvent`, and `NotBefore == nil` in `requireNotification`.

3. **High — `core/queue.Evaluate` can pass with broken FR-31 routing, empty `Route.Source`, non-schema-valid `Wait.Holders: nil`, and `deliver` runs stealing `agent_slots`.**
   - Every test uses only the `*/*/*` row of `config.example.json`. `TestFR34PinnedAccountConcurrency` (`queue_test.go:132-135`) omits `p.Route.Source`, `TestFR26UnpinnedAccountLimit` (`queue_test.go:171`) checks only `AccountID`, and no `execute` admission is fed into `task.Apply`. Returning hardcoded `Table[0].Candidates[0]` with `Route.Source == ""` passes all 22 tests and fails `core/task.Apply` (`validateRouteEnums`, `core/task/validate.go:194`).
   - No test places an active (`starting`/`running`/`stopping`) `deliver` run alongside a queued task or waiting `execute` run, so counting non-waiting `deliver` runs against `agent_slots` passes `slots_test.go`.
   - `contracts/api-read.v1.json:770-776` requires `wait.holders` to be a non-nullable JSON `array` (`[]`), yet `helpers_test.go` never validates `Wait` values against `faro/api-read.v1#/$defs/wait` or checks `Holders != nil`.
   - **Simplest fix:** Validate every emitted `contract.Wait` against `faro/api-read.v1#/$defs/wait` inside `evaluate()` (`helpers_test.go:90-99`); add a routing-specificity case (specific `(work_type, stage, tier)` beats `*/*/*`, plus `role.default_model` if in scope) and feed one `execute` admission into `task.Apply` (or assert `CLI`, `Model`, `Effort`, `Source`); put one `running` `deliver` run in `TestFR23AgentSlotsDrainDown` and verify `agent_slots` ignores it.

4. **High — `core/ops.Apply` leaves DDL-enforced switch/alert invariants and `send_notification` completion unpinned.**
   - `contracts/event.v1.json:710-722` allows `0..64` or `null` for `switch.set.value`, so JSON Schema permits `pause` with `value = 2` or `nil`; only `core/ops` prevents a `0001_init.sql:252` `CHECK` failure. Neither those nor `agent_slots = -1` are tested.
   - `0001_init.sql:266` enforces unique open `(kind, subject)` on `alerts`, yet `TestFR68AlertLifecycle` (`notify_test.go:50-76`) never tests raising a duplicate open `(kind, subject)` alert or clearing an unknown/already-cleared alert ID (both must reject with 0 notifications).
   - `TestH6ScheduledMaintenanceCadence` (`ops_test.go:67-82`) omits `c.Record.Schema`, `c.Record.ID`, and `c.Record.CreatedAt`, and never tests `command.finished {kind: "send_notification"}` with `matched == nil` (or `run_maintenance` with `matched == nil`).
   - When `TestD107OpsText` (`ops_test.go:120`) and `TestFR23SlotOverrideUpperBound` (`slots_test.go:163`) accept `event.rejected`, they do not verify `ReasonCode == contract.RejectReasonSchemaInvalid`.
   - **Simplest fix:** Add `pause` `value=2`/`nil` and `agent_slots` `-1` to `TestFR23SlotOverrideUpperBound` and check `ReasonCode == schema_invalid` on rejection branches; add duplicate open `(kind, subject)` alert and unknown alert clear cases to `TestFR68AlertLifecycle`; assert `Schema`/`ID`/`CreatedAt` and add one `command.finished {kind: "send_notification"}` (`matched == nil`) case in `TestH6ScheduledMaintenanceCadence`.

5. **Medium — Stub API in `acceptance/step4/README.md` still forces unnecessary/over-wide shapes (D-122).**
   - `core/queue.CheckIntake(s Snapshot, spec contract.TaskSpec, matchedReplay bool) contract.ErrorCode` (`README.md:107`, `queue_test.go:259`): transactional `reject_if_paused` + `EventByIdempotencyKey` replay belongs to Step 6 (`ADR-0006 §1.1:20`, `phase-3-slice.md:54`). Forcing `CheckIntake` to take a full `queue.Snapshot` plus a caller-computed `matchedReplay bool` adds dead API to `core/queue` and couples intake to the full scheduler snapshot.
   - `core/queue.GateDeadline` (`README.md:92-95`) embeds a full `contract.GateRecord` (13 fields including `Options`, `Context`, `Question`), whereas `OpenGateDeadlines` (`db/queries/queue.sql:29`) selects only `(id, task_id, default_option, deadline)` + `e.seq` (plus `kind` if needed for `GateKindTable`).
   - `core/ops.Switch` (`README.md:50-55`) embeds `contract.EventPayloadSwitchSet`, which carries `ExpiresSetSeq` (not a column on `switches`, `0001_init.sql:240-253`) and `Cause`/`Reason` (not selected by `SwitchRows`, `db/queries/queue.sql:22`).
   - **Simplest fix:** Remove `CheckIntake` from `core/queue` (keep the real `reject_if_paused` + replay probe in Step 6 per `README.md:26`). Flatten `queue.GateDeadline` to `{ID, TaskID contract.UUID; Kind contract.GateKind; DefaultOption contract.Key; Deadline *contract.Timestamp; OpenedSeq contract.Seq}` and `ops.Switch` to `{ID contract.UUID; Kind contract.SwitchKind; Value *int; SetSeq contract.Seq; CreatedAt contract.Timestamp; ExpiresAt, SupersededAt *contract.Timestamp}` so both match `db/queries/queue.sql` 1-to-1.

**Verdict: fix step needed**

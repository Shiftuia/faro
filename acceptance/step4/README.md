# Acceptance tests: Ф3 step 4 (`0004-core-queue-ops`)

The pure queue evaluator `core/queue`, the ops aggregate `core/ops`, `notify` and the derived id source.
`task_end_test.go` (task-end-notifications) assumes `notify.For(in, derived, notify.Routes{Sinks, NotifyOnEnd}, nextID)`, `notify.Sink{Kind, Target, Templates}` and `notify.Sinks(cfg.Notify)`, every payload naming its `sink`.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step4/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step4.md`; the shared harness rules are in that skill.

## Emergency stop and account switches (task 1142)
One suite across packages: `owner_switches_test.go` here (core), `acceptance/step6/halt_notify_test.go`, `acceptance/step12/halt_test.go` and `acceptance/step12/owner_switches_test.go` (engine, API, CLI, UI), `acceptance/step10/halt_realproc_linux_test.go` (tag `realproc`). `TestFR23SwitchValueBounds` now refuses pause 3 (2 is the halt); step1 pins the 15 API operations.

**Contracts (regenerated with the tests).** `switch_kind` gains `account_off` and `cli_off`, with an optional `subject` on `switch_request` and on the `switch_set` payload; `stop_cause` gains `halted`; `wait_kind` gains `halted` and `account_off`, and a wait an optional `accounts`; `queue` gains `halt` (the active pause row while it is 2, else null) and `clis_off`, `queue_account` gains `switched_off`; `GET /v1/switches` answers `switch_list`; `notification_template` gains `halt`. The decoder entry for `switch_list` and the forward migration (0004: the switches subject and widened CHECKs, `stopped` with `halted`) are the implementer's.

**Pinned choices.**
- Pause 2: no claim and no admission of any stage kind, each with a `halted` wait (first in a task's waits) naming the switch; pause 1 still admits waiting runs. Intake queues; `reject_if_paused` gets `409 paused`.
- Every running run gets one `stop_job` with cause `halted` and `grace_s` = `limits.stop_grace_s`; its end is `stopped`, `stop_cause` `halted`, no failure, no gate, no new run; the task is `queued` at the run's stage. A restarted writer keeps the owed stop pending and claims nothing while halted.
- After pause 0 the stage's next run is fresh: new session, `resumed_from` null, no `previous_failure`; its first transient failure takes the first backoff step.
- Operator halt on and off each queue one `halt` notification whose text names the actor id and the reason; pause 1 on and off send none.
- `account_off`/`cli_off` take 0 or 1 and a subject (a configured account; a cli some account names); the global kinds take none; refusals are `422 schema_invalid` storing no switch; the idempotency key covers the subject. A running run on an off account is not stopped.
- Routing skips off accounts: the next account of the candidate, then the next candidate. None left: `account_off` naming the off accounts in candidate then config order (an available but full account stays `account_busy`). A pinned retry on an off account waits `account_off` naming it, never an evaluation error. An expiry restores its own subject only.
- `GET /v1/switches`: the active rows not at their default, in `switch_kind` order then subject. CLI: `halt on --reason T`, `halt off`, `account off ID --reason T`, `account on ID`, `cli off CLI --reason T`, `cli on CLI` (one POST each, the answer printed), `switch list` (the document unchanged); a usage error exits 2 sending nothing, a refusal exits 1 naming the code.
- UI header `#health`: one `.halted` element reading `HALTED` while pause is 2; an off account has a `.chip.chip-off` naming it and reading `off`.

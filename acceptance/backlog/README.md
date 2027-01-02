# Acceptance tests: backlog (B1) and compact navigation (N1)

Backlog state, release, labels, priority, archive, list filters, the one-line CLI and the UI's backlog section (task 979).

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
`go test ./acceptance/backlog/`. No network, no regex, fixed clocks and ids. Engine tests go through `api.NewWriteHandler`; read tests write rows directly as the writer stores them, including `task_labels(task_id, label)` and `tasks.archived_at`.

## Contract (written by the tests stage; regenerate with `make contracts`)
- `common.v1`: `task_state` gains `backlog`, `state_cause` gains `released`, `task_label` (1..64, key rule).
- `task-spec.v1`: `release` (absent or true: queued; false: backlog) and `labels` (unique, at most 32).
- `event.v1`: inputs `task.released {work_type}` (the re-pinned ref), `task.labelled {add, remove}`, `task.priority_set {priority_class}`, `task.archived {}`; all applied by `core/task` through the single writer.
- `api-write.v1`: `release_request`, `labels_request`, `priority_request`, `archive_request`, each answered `accepted`; routes `POST /v1/tasks/{id}/release|labels|priority|archive`, permission `submit`. The decoder registry entries for them are the implementer's.
- `api-read.v1`: `task` and `task_summary` gain `labels` (ascending) and `archived_at`; `task_list` gains `computed_at` (the read clock). `api.v1.yaml`: 18 operations; a task path takes the id or the decimal seq; `GET /v1/tasks` takes `repo`, `work_type`, `text`, `archived=true|false`, each at most once, and `label` (every one) and `any_label` (at least one), each up to 32 values, all ANDed.

## Choices and defaults
- Intake with `release:false` answers 201 with state `backlog` (state change `null>backlog:submitted`). Release: `backlog>queued:released`, `enqueue_seq` = the `task.released` event's seq. It re-runs intake's checks against the latest `config.applied`; a refusal answers intake's code (`unknown_work_type` 422, `work_type_preview` 409, ...), records nothing and leaves the task on its old pin. Releasing any other state is 409 `invalid_transition`.
- Cancel from backlog is instant (`backlog>cancelled:cancelled`, no run, no command).
- Labels: edits in any state; an empty edit, a label in both lists, or a key-rule breach (spec or edit) is 422 `schema_invalid`; adding a present label or removing an absent one is a no-op.
- Priority: only in backlog; otherwise 409 `invalid_transition`; the summary's `priority_class` reads it.
- Archive: done or cancelled, once; `archived_at` = the archive's time. Auto-archive: a terminal task closed 30 days or more before the clock is archived by the time `engine.Schedule` returns (writer records it) or reads derive it at the read clock; `archived_at` is non-null either way. Lists hide archived tasks unless `archived=true`.
- `text`: words are maximal runs of Unicode letters and digits; every word of the text must equal, case-folded, a word of the title or brief (not acceptance, not labels); no word in the text is 422. Matched in Go, no LIKE.
- Filtered pages keep the keyset rules: newest first, `next_before_seq` only while more matching tasks remain.
- `step1`: the DDL enum markers are checked on the migrated schema (a rebuilt `tasks` supersedes 0001's list); `task_labels` joins the table list; 18 operations. `step12`/`daemon`: `task list` JSON tests pass `--json`; the screen may make 7 list reads.

## CLI
- `faro task list` prints one line per task: `seq, state, work_type, repo|-, labels,joined|-, age, title, hint` tab-separated; age floors `computed_at - created_at` to `Nd`, `Nh`, `Nm` or `Ns`; a tab or line break in a title prints as a space; hint is the class (backlog, queued), the current stage (running), `gate:<kind>` (blocked) or the outcome code (ended). `--fields` picks from `id seq state work_type repo labels age title hint priority`; `--json` prints the document; `--archived` takes no value; filter flags `--state --repo --label --any-label --work-type --text`, the two label flags repeatable and sent as given; an excess value is the server's refusal (exit 1).
- `#N` or `N` stands for a task id in every task command; a `#` without digits is a usage error.
- `faro ready [--repo --label --any-label --work-type --text]`: every backlog task (all pages) by class, then seq. `faro attention [--hours N]` (default 24, N >= 1): blocked tasks first, then tasks cancelled within N hours of `computed_at`, archived ones excluded.
- `faro task release|archive <id...>`, `task label <id> +x -y`, `task priority <id> p1|p2|p3`: one POST per task in order; on success exit 0 with nothing on stderr; one refusal still tries the rest, then exits 1 naming its code.
- `faro task cancel <id...> --reason TEXT` (task 1520, `cancel_cli_test.go`): one `faro.task-cancel.v1` POST per task, as release; `--reason` is required, non-empty and given once, else exit 2 before any request. A local write in the command table.
- Kill metric (`budget_test.go`): over 200 tasks `faro attention`, `faro ready --repo hostres` and `faro task list --text zephyrine` each print at most 4,000 bytes (~1,000 tokens).

## UI
`ui.New` over the read handler: `/ui/` and `/ui/live` hold `<details id="backlog">` (no `open`) after `id="queue"`, one `href="tasks/<id>"` with the title per backlog task, nothing else; the counter strip has `id="count-backlog"` showing the count. No form, button or input.

## Migration
`migrate_test.go` builds a database with the three released migrations and rows in every released state, then opens it with `store.OpenWriter` and runs `store.Migrate` with the shipped set: every released column of every row is unchanged, integrity and foreign keys hold, the table takes `backlog` and refuses an unknown state.

## Resume (task 18370)
`resume_test.go` here (refusals, CLI); the flows on local Git are `acceptance/step10/resume_test.go`.
- Contract (tests stage): `api-write.v1` `resume_request` (`faro.task-resume.v1`: `idempotency_key`, optional `from_stage` and `note` 1..2000) answered `intake_response` (201; 200 for a repeat) and error code `no_output` (409); `common.v1` `task_resume {run_id, commit, diff_base, from_stage}`; `api-read.v1` `task.resume` (null unless resumed); `event.v1` `task_submitted.resume` (optional); `api.v1.yaml` `POST /v1/tasks/{id}/resume`, permission `submit` (23 operations). The decoder registry entry is the implementer's.
- `(*engine.Engine).ResumeTask(ctx, actor, id, contract.ResumeRequest) (contract.IntakeResponse, error)`; a refusal is an `*engine.Refusal`, checked in order: not ended or ended landed `invalid_transition`, no recorded rw-main output `no_output` (a task cancelled before any run), a `from_stage` the work type lacks `schema_invalid`; unknown task, reader and malformed body as every task write. A refusal stores nothing, its key included.
- The new task: the old title, brief, acceptance, tier, priority, repos and work type; `rerun_of_task_id` the old task; brief starting `Resumed from #<seq> (ended <code>): <note>`, the old brief after it; resume record `run_id`/`commit` the old task's newest output (its exhausted end's `delivery_ref`), `diff_base` the old first output's base, `from_stage` the request's or the entry (`write_tests`). Same key and request: the same task, `created` false; same key, another note: `idempotency_conflict`.
- Its first run starts on the old change put on origin main's new head: its checkout holds main's fix, the old test and code, its HEAD's one parent is that head, and its output (a check's too) is based on it; no branch appears on origin. From `check` (after `check_exhausted`) the check runs first and passes; from the entry, write_tests, implement and the check run and the task ends `checked`.
- The chat `task_ended` notice of a `test_return_exhausted` end names `faro task resume #<seq>`. The failure gate's hint is not pinned.
- GC (`maintenance.New(...).Run`, clock past `workspace_retention_days`) keeps the resumed run's `refs/faro/out/<hex>` while the resumed task has not ended, and deletes it once it has.
- `faro task resume <id|#seq> [--from-stage S] [--note TEXT]`: one POST for exactly one task; each flag at most once and non-empty; a usage error exits 2 before any request; a refusal exits 1 naming its code. A local write in the command table.
- step10's `resumeRig`: writer, dispatcher, container worker and `dispatch.Notifications` (a recording chat sink, run before each dispatch pass); `checkBoundFlow` puts dev.repo's failed-check edge (bound 2, `check_exhausted`) back into the v11 cut.

## Notify ref (task 44566)
`notify_ref_test.go` here (create, show, events, the filter, the CLI); the webhook body is `acceptance/step6/notify_ref_test.go`, a resume's own ref `acceptance/step10/resume_test.go` (`TestAResumeKeeps...`).
- Contract (tests stage): `common.v1` `notify_ref` (1..256 characters; printable: no C0, DEL or C1 control character, a semantic rule answered `schema_invalid`); optional `notify_ref` on `task-spec.v1`, the `event.v1` envelope, the `common.v1` `notification` and `api-write.v1` `resume_request`; `api.v1.yaml` `GET /v1/events` takes `notify_ref`.
- The spec owns it: `faro task show` shows `task.spec.notify_ref`; nothing changes it after create (the same key with another ref is `idempotency_conflict`; labels, priority and release keep it). A follow-up sets its own or none; a resume keeps the ended task's unless its request sets one.
- Every event of a task with a ref carries it in `/v1/events`; an event of a task without one, or of no task, has no member (not null). `notify_ref=R` matches whole, ANDs with `task`, `since` and `limit`; a malformed or repeated value is 422 `schema_invalid`.
- `faro events --notify-ref R`: the query sent whole; empty, valueless or repeated exits 2 before any request.
- A notification about a task carries its ref in the webhook body, absent without one. Not pinned: the chat sink, the UI, task lists.

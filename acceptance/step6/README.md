# Acceptance tests: Ф3 step 6 (`0006-engine-intake`)

The engine single-transaction loop, startup requeue, dispatch and the authenticated write API.
`notifications_test.go` sends notifications through the Notifier port on a fake clock with a recording fake (messages, retries and their alert, the per-template rate limit) and checks the webhook adapter against a local HTTP server.
`task_end_test.go`, `sinks_test.go` and `webhook_test.go` (task-end-notifications) assume `dispatch.Sinks{Chat, Agent}` in `dispatch.NewNotifications(db, w, sinks, cfg, now)`, `notify.Message.Seq` and `.TaskEnd`, the column `tasks.notify_on_end` (0 or 1) and `webhook.New(url, secretFile, timeout, now)` in `adapters/webhook`; `sinks_test.go` drives `Serve` and moves the fake clock inside a send.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step6/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step6.md`; the shared harness rules are in that skill.

`halt_notify_test.go` belongs to task 1142; its choices are in `../step4/README.md`.

`test_return_test.go` (task 1679): a `dev.repo` v2 test author stopping for a capacity loss reports a result through the writer. A fitting `done` stands; an entry-run `test_right`, which answers no return, is unfit by the same history-aware rule core applies, so the writer's classification lets the capacity loss decide (`failed(capacity_lost)`, attempt 2 waiting, no gate). The fixture seeds every shipped result schema and binds the `dev.repo` roles.

`found_test.go` (task 3791): dev.repo v5 and dev.repo-lite v8 results carry `found` items; when the writer accepts the run it files each, in the same commit (one write transaction), as a backlog task: title, tier and primary repo from the item, `p3`, the parent's work type pinned as currently applied, labels `found-by-<parent seq>` and the item's kind, the brief holding the item's brief and `#<parent seq>`, one `task.submitted` per task caused by the run's `stage_run.ended`, no stage run. A review's distinct non-blocking findings are items too (task's repo; brief holds `path:line` and the message; title one line of 1..200; tier and kind not pinned); blocking ones never. One item of one parent is filed once however often it is reported (a repeated end, a later run, twice in one result); an unfit result files nothing; a task pinned to `testdata/dev.repo.v4.json` routes as before and files nothing. Not pinned: the idempotency key's form, the actor, an item naming an unconfigured repo, notifications.

`v9_test.go` (task 8794): a task on the shipped `dev.repo` v9 (its terminal outcomes registered in `ref_outcome_codes`) whose implementer ends `recheck` after a failed check, then lands, files one backlog task `flaky: <test>` per recheck test (tier S, kind `defect`, the evidence in its brief) in the transaction of the integrate run's end, nothing before. A found item's brief past 4000 characters is filed clipped, not dropped (its start kept, the end cut, the run whose stored result keeps the whole named, at most 5000 characters with faro's trailer); one of exactly 4000 is filed whole. The existing `found_test.go` flows run on `dev.repo` v8 as released (`shipped.AllWorkTypesReleased`).

`retry_detail_test.go` (task 8796): a worker-judged `invalid_output` end through the writer opens no gate; a new engine's scheduling publishes the retry's start job (attempt 2) whose `job.spec.agent.inputs.previous_failure_detail` names the end's validator error path and keyword, so the detail is stored, not held in memory.

`digest_test.go` and `breakage_test.go` (task 15686): the chat sink is the real Discord adapter posting to a local server; a pass is `dispatch.Notifications.Once` twice at one fake-clock instant (the dispatcher's pass, and so `Serve`, evaluates the digest and rule a through its writer), and a (re)start is a new engine with `Startup` plus a new dispatcher. Pinned: the digest is `digest.composed` (its local `day`, one per day) at `digest_at` in `timezone`, a missed slot goes out at the next start that day; its first line counts ends closed in the 24 h before the slot (landed, `cancelled`, and `failed` or exhausted ends grouped by the stage they ended at, count descending then name), then `$` and the cost to whole dollars; the stuck line groups tasks past `stuck_after_h` by current stage (since its latest entry), `gate` (open gate's age) or `queued` (`enqueued_at`), count descending then name, three lowest seqs each, backlog never; nothing ended, costed or stuck is `faro: тихо`. Rule a raises and clears `no_runnable_account` once each, one post each. Not pinned: the accounts line beyond naming the account, the alert posts' wording, rule b (not built).

`pass_cost_test.go` (task 16927): the daemon repeats its dispatch, maintenance and notification passes every second, so one pass's cost must not grow with the outbox's history. Cost is the database pages a pass reads on the pool's one connection (`sqlite.DBStatus` cache hits plus misses), deterministic for one database and plan. Over 400 seeded ended runs (a done `start_job` of about 6 KB and a sent `alert` and `gate_opened` each, ended days before the clock), an idle notification pass, a notification pass holding a due alert under the rate limit, an idle `dispatch.Once` and an idle `Maintenance.Once` each read at most 32 pages more than over an empty outbox; a restarted notifier still holds a due alert until the interval after the last send before the restart. Not pinned: how the rows are found (index, query or memory), the writer's cost of recording a send, the capacity pass's `BrokerWork`.

`design_test.go` (task 17744): through the writer, the scheduler places a shipped `dev.repo` v13 task at its tier's entry (M at `design`, S at `write_tests`; `newDevFlowSpec` edits the submitted spec), and the write_tests start job after a done design holds the note at `job.spec.agent.inputs.context[0]`. `devConfig` binds the read-only `architect` role to `dev.repo`; `newV9Flow` requires v12 and its review writes `faro/result.review.v3` (`reviewDoneAs`).

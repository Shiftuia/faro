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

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

# Acceptance tests: Ф3 step 7 (`0007-leases`)

The leases component: sessions, submit reconciliation, the watcher, history resets and the event subscriber.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step7/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step7.md`; the shared harness rules are in that skill.

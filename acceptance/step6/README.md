# Acceptance tests: Ф3 step 6 (`0006-engine-intake`)

The engine single-transaction loop, startup requeue, dispatch and the authenticated write API.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step6/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step6.md`; the shared harness rules are in that skill.

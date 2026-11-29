# Acceptance tests: Ф3 H2 hardening

Pre-step-4 hardening at the contract, pure core and SQLite boundaries.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/h2/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/h2.md`; the shared harness rules are in that skill.

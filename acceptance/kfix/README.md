# Acceptance tests: minor defects K-3 to K-9

Fixes of the minor defects K-3, K-4, K-5, K-7, K-8 and K-9.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/kfix/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/kfix.md`; the shared harness rules are in that skill.

# Acceptance tests: Ф3 step 3 (`0003-core-task`)

The pure task aggregate `core/task`, the stage graph `core/graph` and the work-type loader `worktype`, with the invariant oracle.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step3/
go test -short ./acceptance/step3/                             # 12 instead of 60 seeds
go test ./acceptance/step3/ -run 'TestRandomSequences/seed=17'   # replay one seed
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step3.md`; the shared harness rules are in that skill.

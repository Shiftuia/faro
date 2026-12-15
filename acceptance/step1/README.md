# Acceptance tests: Ф3 step 1 (`0001-module-contracts`)

The Go module and lint, `make contracts`, the strict decoder registry, schema and DDL rules, and the hostres pin.

Target state only (task 22724, `target_state_test.go`): the repository keeps no status page; no tracked file outside the frozen released copies (`acceptance/internal/shipped/released/`, `config/work-types/`, `testdata/`) names it or links to it, and `doccheck.toml` sets no `status_*` key.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step1/
HOSTRES_CHECKOUT=/path/to/hostres go test -run TestHostresCheckoutDrift ./acceptance/step1/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step1.md`; the shared harness rules are in that skill.

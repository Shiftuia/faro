# Acceptance tests: Ф3 step 5 (`0005-store-config-roles`)

forward migrations, sqlc bindings, `store.ReadTx`, the timestamp codec, TOML config, startup integrity and git-pinned roles.
`agent_sink_config_test.go` (task-end-notifications) loads `[notify.agent]` into `cfg.Notify.Agent` (`contract.ConfigNotifyAgent`).

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step5/
```
No network and no regex; databases and repositories live in `t.TempDir()`.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step5.md`; the shared harness rules are in that skill.

Declared outcome rules (`outcome_rules_test.go`): config load refuses an active declaration whose execute stage lacks a rule for an outcome, or whose `rw-main` rule lacks `tree_policy`, naming the stage.

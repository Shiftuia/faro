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

## Task 25813: roles from agent-skills main

AC-1: a role or skill change pushed to agent-skills main is used by the next stage with no faro restart; rw stays
owner-gated in faro.toml.
- `skills_source_test.go`: `roles.NewSource` over a clone of a remote an author moves, on a fake clock. The first ask
  fetches; a push within the minute is not fetched, one after it is; a failed fetch keeps the last fetched commit and
  its roles, never an error, and a later fetch catches up; a broken `role.yaml` leaves only that role out; a 40-hex
  ref stays put.
- `roles_test.go`: `roles.LoadRole` reads the bridge from `role.yaml` at the job's commit, loads a role no config
  names, refuses broken bridge keys, and refuses an `rw` ceiling outside `roles.rw_allowed` naming both.
- `config_test.go` `TestConfigRefusesARoleBridgeTableNamingRoleYAML`: a `[roles.<id>]` table fails naming it and
  `role.yaml`; an omitted `agent_skills.ref` is `main`. Config load no longer checks roles; intake and prepare do.
- agentrun: the engine on the port (a push used by the next job, a new ro role, rw outside `rw_allowed`, a removed
  role); daemon `TestServeTakesARolePushedToAgentSkillsMain`: `faro serve` on `ref` main fetches its clone and takes a
  role pushed to the remote, named by no config.

Assumed API (contracts committed):
- `config.v1` `roles` is `{rw_allowed: [key]}`; `agent_skills.ref` defaults to `main`; `role_bridge` moved to
  `common.v1` (`contract.RoleBridge` unchanged). `role.yaml` (version `'1'`) adds `work_types` and
  `permission_ceiling` (required, non-empty), `default_model` (`{cli, model, effort}`, optional) and `image`.
- `engine.Roles` is the port: `Current(ctx) (contract.GitSHA, map[string]contract.RoleBridge, error)`, the commit the
  ref names now and every valid role's bridge there. `engine.New`, `engine.NewWithBroker`, `daemon.Run` and
  `daemon.RunAPI` take it in place of the commit; `Engine.Reload(ctx, next, revision, types)` drops the commit;
  `api.ReadDeps.Roles` routes the work-types read. `task.Env.Roles` and `queue.Snapshot.Roles` carry the bridges.
- `roles.NewSource(current func() contract.Config, now func() time.Time) *roles.Source` implements the port;
  `roles.Load` and `Set.For` are gone.


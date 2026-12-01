---
name: roles-and-permissions
description: Use when changing role manifests, the roles bridge in config, role loading at the agent-skills commit, prompt assembly, stage permissions and their intersection with a role ceiling, rootless container isolation, or the read-only checks after a stage.
---
# Roles and permissions

The rules are in `docs/SPEC.md` (FR-19 to FR-21, FR-58, "Worker, systemd and run files" permissions paragraph).

## Roles
- A role is `roles/<id>/role.yaml` plus its ordered instruction files in the agent-skills repository, read from the commit recorded by `config.applied`, plus the `[roles.<id>]` config bridge (permission ceiling, default model, compatible work types). The bridge exists until agent-skills `role.yaml` carries those facts itself.
- `roles.Load(ctx, cfg, ref)` (`roles/roles.go`) resolves the ref to a 40-character commit and reads every configured manifest and instruction blob with `git show` at that commit, never from the checkout: a moved ref, a dirty worktree or a replacement object (`--no-replace-objects`) cannot change the bytes. `Set.For(id, workType)` returns deep copies.
- Manifests are strict YAML (`KnownFields(true)`): `id`, `status: active`, a non-empty `instructions` list of in-repository relative paths (no absolute path, no `..` escape, no `null` entry), each a regular file in the pinned tree (no symlink). Missing commits, manifests or bridges fail the load.
- Git runs isolated: `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, `core.hooksPath=/dev/null`, and the configured git timeout.
- Config load requires, for every stage-declared role, a bridge that lists that work type. Intake refuses an unknown or incompatible role; startup refuses non-terminal tasks or runs whose role is gone.

## Prompts
The worker assembles the prompt (`worker/stage.go`) in fixed order: stage preamble from the contract, role instructions, stage instructions, task brief and its `AC-n` list, typed stage inputs (gate answer, budget extension, previous failure, escalation). `prompt_sha256` and the agent-skills commit are stored on the run. The role and stage text come from the `Instructions` port, implemented in `cmd/faro/serve.go`'s `instructionsFor`: it resolves the job's own `job.Spec.Agent.AgentSkillsCommit` with `roles.Load` and `Set.For`, never this daemon's own startup ref (K-93), and looks the stage text up by `(work_type, version, stage)`, failing closed on a tuple nothing has written guidance for (K-96). `roles.InstallSkills` installs each selected skill, read from that same commit's root `skills.yaml` registry, into the workspace's `.claude/skills/<skill id>` (the id the registry keys it under, never its own, possibly nested, `target`), never into the account home, confined to the owned workspace without following a symlink the checkout may already hold there and refusing any collision with it (K-91, K-92).

## Permissions
- Effective permission = the work-type stage permission (`ro`, `web`) intersected with the role ceiling. No agent stage gets push, deploy, docker mutations, sudo or writes to a live checkout.
- Step 10 enforces the stage and role permission ceiling in the per-run container defined by ADR 0026. Read-only stages mount their independent checkouts read-only. A detected write to the run checkout ends the run as `permission_violation` (FR-58). The pilot disables research web access.

## Tests
`acceptance/step5/roles_test.go` (pinned commit, manifest validation, instruction entries), `acceptance/step6/` (`TestQueuedPinnedExecuteRole`, `TestGitReplacementCannotChangePinnedInstructions`), `roles/roles_test.go`. Permission enforcement tests arrive with step 10 under the `realproc` tag.

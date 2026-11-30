---
name: roles-and-permissions
description: Use when changing role manifests, the roles bridge in config, role loading at the agent-skills commit, prompt assembly, stage permissions and their intersection with a role ceiling, the sandbox and docker shim, or the read-only checks after a stage.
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
The worker assembles the prompt (`worker/stage.go`) in fixed order: stage preamble from the contract, role instructions, stage instructions, task brief and its `AC-n` list, typed stage inputs (gate answer, budget extension, previous failure, escalation). `prompt_sha256` and the agent-skills commit are stored on the run. The role and stage text come from the `Instructions` port, whose loader over `roles` is not built. Role skills are to be installed into the workspace's `.claude/skills`, never into the account home; nothing installs them yet, and the runner writes none (`docs/status.md`).

## Permissions
- Effective permission = the work-type stage permission (`ro`, `web`) intersected with the role ceiling. No agent stage gets push, deploy, docker mutations, sudo or writes to a live checkout.
- Enforcement (step 10): `ReadOnlyPaths=` on the workspace and live checkouts, `ReadWritePaths=` on run dir, account home and temp dir; always `InaccessiblePaths=/run/docker.sock` and the broker's admin socket and token dir; a refusing `docker` shim first on `PATH`. If the step-2 sandbox spike finds properties unsupported in user units, the fallback is the tool allowlist + shim + post-run checks, and `/health` reports `sandbox: degraded`.
- After a read-only stage the workspace tree and status and every live checkout's HEAD and status must be unchanged, else `permission_violation` (FR-58). How the live-checkout baseline survives restarts and how human edits are told apart is decided in step 10; any change to FR-58 needs a spec amendment.

## Tests
`acceptance/step5/roles_test.go` (pinned commit, manifest validation, instruction entries), `acceptance/step6/` (`TestQueuedPinnedExecuteRole`, `TestGitReplacementCannotChangePinnedInstructions`), `roles/roles_test.go`. Permission enforcement tests arrive with step 10 under the `realproc` tag.

# Change: check-stage

## Why
An `rw-main` run (E3) now leaves one harvested commit (E4), but nothing checks that commit outside the agent's own container: the agent may run the repo's check, and that run never counts. E5 of Next 6 builds stage kind `check`: Faro runs the repo contract's own check once, on a fresh clone of the recorded commit, in a container with no model socket and no token, and routes on its exit. The owner's rule of 2026-12-04 sets the baseline: agents already work on the owner's host with open internet, so containers stay (file and resource isolation, a clean clone) and `--network none` stays available, but it is no longer forced. A stage declares the network it needs.

## What Changes
- **work-types-and-roles**: stage `network` (`none` by default, or `open`, only on execute and check stages); kind `check` built, with result `faro/result.check.v1`, verdict routing (`passed`, `failed`) and three failure classes for a check that never ran; check settings from `[dev.check]` (`argv`; `timeout_s`, default 1800; `output_bytes`, default 16 MiB; `env`); a check stage takes input only from `rw-main` execute stages. FR-11 is re-added under a new heading without its scenario on unbuilt capabilities, since the last one the loader refused is built. `dev.repo-lite` v4 keeps the one gap `local-branch-delivery`, and its `implement` and `check` declare `open`. v3 shipped in v0.18.0 and joins the released ledger.
- **run-isolation**: one container per check run; the check's output and time limits; an agent container's network follows its stage.
- **gates-and-owner-controls**: a failed check's failure gate carries context source `check` and the result's `log_tail`, and its question holds the tail's last line.
- **Contracts** (written with this change, regenerated with `make contracts`):
  - `common.v1`: `stage_network`; `faro/result.check.v1` among the known output contracts.
  - `work-type.v2`: stage `network`; the loader rules (check inputs, `open` only where a container runs); "check not yet built" dropped.
  - `repo-contract.v1`: `[dev.check]` `timeout_s`, `output_bytes` and `env` (`env_var`).
  - `job.v1`: `network`; `spec.type` `check`; `spec.check` (`check_spec`: image, env, `timeout_s`, `output_bytes`); `dev` also on a check job.
  - `gate.v1`: context `source: check` and `log_tail`.
  - New `result.check.v1.json` with three examples; `internal/contractgen` names its root `CheckResult`.
- **No DDL**: kind `check`, the schema id and its routing keys are reference rows the build registers; gate context is JSON.
- **Config**: capacity key `check` is an ordinary `[capacity.check]` row. Ansible adds it before `dev.repo-lite` turns active.

## Decisions
- **Network is a declared stage need, not a permission.** `open` only drops `--network none` and gives Podman's ordinary rootless network. An agent keeps its model socket and proxy unchanged. Research declares nothing and keeps its digest and `none`.
- **A check job reuses `rw-main` Prepare.** Workspace kind `rw-main`; core fills `dev` (images, harvest settings for `min_free_mib`) and `repos[0].checkout` from the newest `input_from` output. Prepare clones that commit fresh, reads `[dev]` at the main branch's pin, and resolves the toolchain through `dev.images`. It publishes `spec.check` and `dev` with no read-only paths: the check's tree is writable whole and thrown away, so drift checks can regenerate files. No prompt, CLI directory, harvest or out ref.
- **One container per check run.** It follows the agent's lifecycle (stale removal, create, attached start, placement check, `Close`), with Faro's own init as entrypoint (the agent entrypoint needs the socket). It has no socket, proxy or secret. A single `podman exec` runs the argv with `--env` literals only: `TMPDIR=/tmp` and the contract's `env`.
- **Output.** stdout and stderr share one pipe into `<run dir>/check.log` (`0600`), capped at `output_bytes` and counted past it. A ring buffer keeps the last 16 KiB of the whole stream for `log_tail`. Sanitising replaces invalid UTF-8 and every control except tab and newline with U+FFFD, then cuts at most 16384 bytes on a character boundary.
- **Time.** `timeout_s` defaults to 1800, below the S tier's 3600 s wall budget. Past it, Faro ends the exec client and removes the container. The result is `failed` with `timed_out` true and a null `exit_code`. A `timeout_s` not below the job's `wall_s` is refused before any container (`protocol_error`): otherwise the wall budget would end the run first as `budget_exhausted`, not a verdict.
- **Failures, not verdicts:**
  - `toolchain_missing`: the contract's toolchain key is not among `dev.images`.
  - `spawn_error`: the container cannot be created or started, or placement fails.
  - `protocol_error`: no `[dev]`, no checkout commit, a duplicate or malformed env name, or a `timeout_s` not below the wall budget.
- **No `tree_sha` check** (owner cut). The check records no stage output. Its result's `commit` is what a later deliver stage (E6) takes.
- **Residuals for Known defects** (owner rule: edge cases are recorded, not defended):
  - On `open` stages, repo code (the check, the agent's tools) reaches the internet. This is the owner's baseline.
  - A check can print a secret it decoded into `log_tail`, which reaches the gate and its notification.
  - The wall budget still ends a check that Prepare made slow, as `budget_exhausted`.

## Coder brief
Base: branch `check-stage` at this change's test commit. Feature brief: item 6 (`docs/status.md`). Checkpoint 2027-01-29; intermediate point 2027-01-08: a first real task ends `checked` on the host. Kill metric as recorded there.

| AC | Behaviour | Spec scenario |
|---|---|---|
| AC-1 | Stage `network` loads (`none` when omitted, `open` only on execute/check); research keeps its digest; `dev.repo-lite` v4, one gap, `implement` and `check` `open`; v3 in the ledger | work-types-and-roles: Declared network; Development graph; Released versions stay |
| AC-2 | An `open` stage's container has no `--network none`, and an agent keeps its model socket; an omitted network gives `--network none`; the job carries `network` | run-isolation: The declared network; work-types-and-roles: Writable checkout only |
| AC-3 | Kind `check` built: an active check on an `rw-main` input loads, a check on any other input fails naming the check stage; `dev.repo-lite` active without gaps loads at the loader | work-types-and-roles: Check inputs; Status rules; Stage needs |
| AC-4 | Exit 0: the run succeeds `passed` with commit, image, argv, exit 0, tail; checkout is an independent clone at the output commit; published job has the defaults and env; the `passed` edge is taken | work-types-and-roles: A passing check; Published settings |
| AC-5 | Exit 3: `failed`, and a failure gate on the check run with context `source: check`, `log_tail` and the tail's last line in the question; task `blocked` | work-types-and-roles: A failing check; gates-and-owner-controls: A failed check |
| AC-6 | Timeout: `failed`, `timed_out`, null exit, container removed, failure gate | work-types-and-roles: A timeout |
| AC-7 | `toolchain_missing` (no container); `spawn_error` (container created, start refused); `protocol_error` for no checkout and for a `timeout_s` not below the wall budget (no container); no result stored | work-types-and-roles: A check that never ran |
| AC-8 | The check container mounts the checkout alone, writable; `/scratch` tmpfs, `--pull=never`, toolchain image, `--entrypoint`; no socket, CLI directory, proxy, `FARO_`/`CLAUDE_`/`ANTHROPIC_` names or bare `--env`; the exec has `--workdir <ws>`, `--env` `TMPDIR` and the contract's env as `NAME=value` only, and ends with the argv | run-isolation: Nothing to reach the model |
| AC-9 | `check.log` holds exactly the first `output_bytes` bytes (stderr included), `0600`; `output_bytes` counts all; `truncated`; tail ≤ 16384 bytes, valid UTF-8, ends with the last line, controls and bad bytes as U+FFFD, tab kept | run-isolation: Cap and tail |
| AC-10 | `faro/result.check.v1` decodes strictly; the examples round-trip; exhaustive switches cover `ContextSourceCheck` | contracts suite (step1) |

API the tests assume (`acceptance/step10/README.md` and `acceptance/declaration/README.md` repeat it):
- **`worker`**:
  - A `Sandbox` port, `RunCommand(ctx, CommandSpec) (CommandResult, error)`, beside `AgentRuntime`. The struct fields are yours.
  - `Dependencies.Sandbox Sandbox`; `*podman.Runtime` implements it (the tests set the field named `Sandbox` by reflection).
  - A `StageAdapter` for kind `check` (no prompt, invocation kind `initial`).
  - Check Prepare as described under Decisions, publishing `spec.check` (image ref, env, `timeout_s`, `output_bytes` with defaults applied) and `dev` (toolchain, protected, empty `read_only`, `scratch_mib`, `check_argv`, `base`).
  - The result written as `faro/result.check.v1` with routing key = status.
  - Keep `worker` from growing (K-130): put the capped writer, the tail sanitiser and result building in a small new package under `worker` (standard library and `contract` only), and add it to `.go-arch-lint.yml`.
- **`adapters/podman`**:
  - Check create args as under Decisions; `--network none` for both kinds exactly when `job.network` is absent or `none`.
  - The exec reads one pipe for stdout and stderr; the timeout ends the exec client, then `Close` removes the container. A `start` failure is `spawn_error`.
  - The fake Podman recognises the check's exec by the contract argv's first word; it answers `create`, `start --attach`, `inspect`, `exec` and `rm` like an agent run.
- **core** (`core/task`, `core/queue`, `core/graph`, `engine`):
  - Drop every "check is not yet built".
  - The check start job: kind `check`, workspace kind `rw-main`, the task's repo with `checkout` from the newest `input_from` output, `dev.images` and `dev.harvest` as for `rw-main`, `spec.check.image` (config ref, or the key `repo-toolchain`), `network`, the stage's capacity row, no route and no slot, interruptible.
  - Validate a stored check result (decoder, `routing_key = status`) and route it.
  - A `failed` edge to a failure gate opens it with context `{source: check, stage_run_id, log_tail}` and a question naming the stage and the exit (code, signal or timeout), then as many of the tail's last lines as fit 4000 characters.
  - Loader rules per `work-type.v2`. Serve startup refuses a check stage's non-empty `params`. Config load checks a check stage's image key like an agent's.
- **`contract/decode`**: the `faro/result.check.v1` decoder.
- **Declaration**: `config/work-types/dev.repo-lite.json` v4, gaps `["local-branch-delivery"]`, `"network": "open"` on `implement` and `check`.
- **Docs**: `docs/status.md` item 6 records E5 code landed; Known defects for the residuals above; a Not verified row for a real check on the host (the toolchain image, `open` under rootless Podman).

Must not:
- Edit `acceptance/`, `tools/`, `testdata/`, `contracts/`, `openspec/` or any `*_test.go`. Report a wrong test with evidence in `questions`.
- Use regex or SQL `LIKE`.
- Run claude, codex, gemini, agy or any agent CLI (gitleaks and openspec are fine).
- Open `.env`, `~/dev/services/_secrets` or `~/.config/faro/*`.
- Cite review, AC or K ids in production comments.
- Archive this change.

Done when plain `make check` is green three runs in a row. Commit in logical pieces and push.

**Fix pass (2026-12-04), from the review at `/home/shiftuia/agent-workspace/runs/faro-e5/review-r1.md`.** Owner rule: 80/20, simplest correct fix, no new defences. Fix findings 1 (wire the podman `Sandbox` in the payload so a real check runs), 3 (exit 126/127 from podman exec is `spawn_error`, not a verdict), 4 (recovery validates a check result against `faro/result.check.v1` like a live run), 5 (accept `json.Number` exit codes in the gate question), 6 (startup passes check stages' schemas to `CheckStage`), 7 (publish `dev.toolchain` and `dev.protected` in the check job) and 8 (tini as PID 1). Finding 2 (teardown error after a verdict) goes to `docs/status.md` Known defects. No review follows this pass; a combined review comes later. Keep `make check` green.

**Edited before archive (2026-12-04):** `simplify-containers` removed the stage network, so this change no longer adds *Stage network* or modifies *One rootless container per agent run*.

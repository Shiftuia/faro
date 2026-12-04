# Change: local-branch-delivery

## Why
A `dev.repo-lite` run now ends with a checked commit (E5), but nothing hands it to the owner. The owner's rule of 2026-12-03 makes delivery v1 local: no forge push and no GitHub credential. Faro writes the checked commit as a new `faro/*` branch into the owner's own clone of the repo. The owner reviews it, merges it and pushes it by hand, behind the gitleaks hook they already use. E6 of Next 6 builds that Deliverer behind the C6 port. With it built, `dev.repo-lite` has no gap left and turns active.

## What Changes
- **result-delivery**:
  - New `local-branch` Deliverer: it takes a passed check and creates `refs/heads/faro/<task seq>-<last 8 hex digits of the task id>` at the check's commit in the repo's `live_path`.
  - Its replay (intent, probe, `recovered`, `branch_exists`, `unreconciled`).
  - Its result: ref, commit, and the sensitive paths named in a detail.
  - New `CheckRepo` startup check: a Deliverer can refuse a repo a deliver stage may lease.
  - The adapter passes the `worker/delivertest` suite; the replay scenario names its test.
- **work-types-and-roles**: `dev.repo-lite` v5 ships `active` with no gap. The requirement is re-added under a new heading, since it is no longer a preview. The status-rules scenario drops "unbuilt Deliverer". v4 never shipped in a release, so the released ledger is unchanged.
- **Contracts**: `config.v1`'s `live_path` description names the delivery that writes there. Regenerated with `make contracts`. No other contract or schema change.
- **No DDL.** **Config**: each repo a `dev.repo-lite` task may name sets `live_path` to the owner's checkout. Ansible sets it, with `[roles.dev]`, `[capacity.agent-build]` and `[capacity.check]`, before this build is deployed.

## Decisions
- **The local clone is `live_path`.** The repo row already holds the owner's own checkout ("agents get it read-only at most"), and core already copies it into every job's repo. A new config key would duplicate it. The payload still reads no config (ADR 0031).
- **Branch name.** `faro/<seq>-<tail>`, where the tail is the last 8 characters of the task id. `seq` repeats across databases; the id tail does not. The outcome is `faro/<seq>-<tail>@<C>`. No slug of the title, so no shared slug package is needed.
- **Input.** `input_from: [check]` alone. The check result's `commit` is C. The adapter needs no `base`: the harvest already wrote each changed sensitive path into C's message as a `Faro-Sensitive` trailer, and the adapter copies them into its detail.
- **Write.** Run from Faro's own clone through `gitx` (no user or system config, hooks off): `git push --porcelain --force-with-lease=refs/heads/<b>: -- <live_path> <C>:refs/heads/<b>`. The branch is create-only. The push never touches the clone's HEAD, index, work tree or any other ref.
- **Replay** follows the vault's pattern:
  - `intent.json {ref, commit}` is fsynced in the delivery dir before the first push.
  - A probe of `refs/heads/<b>` in the local clone decides each case:
    - at C: `delivered {recovered: true}`;
    - absent: push;
    - at another commit: `rejected(branch_exists)`, the held commit in `detail`;
    - clone unreachable: `spawn_error` with no intent, `unreconciled` with one.
  - No races: only this task writes its branch.
- **Wrong input is a bug, loudly.** Any of these fails `protocol_error` and writes nothing: a source other than `faro/result.check.v1`, a status other than `passed`, a malformed commit, a commit missing from Faro's clone, or a job repo with no `live_path`.
- **Startup check, strict.** A Deliverer may implement `worker.RepoChecker`. Serve asks it about every repo an active deliver stage can lease: the named repo for a `config` lease, every configured repo for a `task_primary` lease. `local-branch` refuses a null `live_path`, a missing path, and a directory with no `.git` entry. The owner's real config therefore gives every configured repo a `live_path` once `dev.repo-lite` is active.
- **Residuals for Known defects** (owner rule: edge cases are recorded, not defended):
  - A local push runs the receiving clone's own config. That clone belongs to the owner and is trusted.
  - A rework (E7) that records a new commit for the same task meets its own earlier branch as `branch_exists`.
  - The UI does not show a delivery's detail; `faro task show` does.

## Coder brief
Base: branch `local-branch-delivery` at this change's test commit. Feature brief: item 6 (`docs/status.md`). Checkpoint 2027-01-29; intermediate point 2027-01-08: a first real `dev.repo-lite` task on doccheck ends `checked` with its branch in `~/dev/doccheck`. Kill metric: no real task delivered by the checkpoint reverts `dev.repo-lite` to a preview.

| AC | Behaviour | Spec scenario |
|---|---|---|
| AC-1 | First delivery: `faro/<seq>-<tail>` at C in the live clone; ref `faro/<seq>-<tail>`, not recovered; the clone's HEAD, index and work tree unchanged; detail `{clone, branch, sensitive}`, with `sensitive` taken from C's trailers in order, `[]` without any | result-delivery: First delivery; Sensitive paths named |
| AC-2 | Replay of one delivery dir, and a fresh dir finding the branch at C: recovered, one write. Branch at another commit: `rejected(branch_exists)` with `detail.held`, branch unchanged | result-delivery: Replay and an occupied branch |
| AC-3 | A failed check, a research source, a job repo with no `live_path`: `failed(protocol_error)`, no branch | result-delivery: Only a passed check |
| AC-4 | `TestLocalBranchPassesTheDelivererSuite` | result-delivery: Replay and an occupied branch |
| AC-5 | `CheckStage` accepts empty params with the check schema alone. `CheckRepo` accepts a clone and refuses no path, a missing one and a plain directory. Serve admits the shipped `dev.repo-lite` only when every configured repo has a clone as `live_path`, else refuses naming the type, `deliver` and the repo | result-delivery: A local clone per repo |
| AC-6 | `dev.repo-lite` v5 active with no gap, graph unchanged; status rules on a preview copy | work-types-and-roles: Development graph; Status rules; Released versions stay |

API the tests assume:
- **`adapters/localbranch`** (new package; add it to `.go-arch-lint.yml` like `adapters/vault`):
  - `Settings{GitTimeout time.Duration}`, `New(Settings) *Adapter`.
  - `*Adapter` implements `worker.Deliverer` and `worker.RepoChecker`.
  - An unexported field `beforePush func(commit string)`, called before every push attempt and nil outside tests (the vault's pattern). The in-package test sets it.
  - `Rejections()` is exactly `[branch_exists]`.
  - `CheckStage` refuses any params, and any source list other than exactly `[faro/result.check.v1]`.
- **`worker`**: in `deliver.go`, `type RepoChecker interface { CheckRepo(repo contract.ConfigReposElem) error }`. A Deliverer that needs something of the repo it writes implements it.
- **`cmd/faro`**:
  - `buildDeliverers` registers `"local-branch": localbranch.New(...)`, with `GitTimeout` from `FARO_GIT_S` like the vault's.
  - `checkStageNeeds(cfg, types, deliverers)` keeps its signature. For an active deliver stage whose Deliverer is a `RepoChecker`, it calls `CheckRepo` on each leasable repo and refuses naming the work type, the stage and the repo id.
- **Declaration**: `config/work-types/dev.repo-lite.json` v5, `status` `active`, no `gaps`. Nothing else changes.
- **Docs**: `docs/status.md` item 6 records E6 code landed. Known defects for the residuals above. A Not verified row for a real local-branch delivery on the host. Host step: `live_path` on every configured repo, set by Ansible.

Must not:
- Edit `acceptance/`, `tools/`, `testdata/`, `contracts/`, `openspec/` or any `*_test.go`. Report a wrong test with evidence in `questions`.
- Use regex or SQL `LIKE`.
- Run claude, codex, gemini, agy or any agent CLI (gitleaks and openspec are fine).
- Open `.env`, `~/dev/services/_secrets` or `~/.config/faro/*`.
- Cite review, AC or K ids in production comments.
- Archive this change.

Done when plain `make check` is green three runs in a row. Commit in logical pieces and push.

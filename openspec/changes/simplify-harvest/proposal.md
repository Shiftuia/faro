# Change: simplify-harvest

## Why
The owner's baseline (2026-12-04): agents already run on the owner's single-user host with open internet, so Faro adds only the 80/20 (a container, a clean clone, a separate check of the agent's commit, gitleaks on commits, loud errors) and deletes defences built against a hostile agent. The harvest of an `rw` run classifies every path before writing (case-folded `.git`, lexical link escape, a mode allowlist, ancestors turned links or files), copies every item into numbered scan files, cross-checks gitleaks' report against its exit code and rescans the path of every other refusal. Two review rounds of the same class produced K-173..K-178 and left K-180..K-184. Protected paths mount Faro's floor read-only inside the checkout and refuse any change to it, so an agent asked to fix a CI workflow cannot succeed, though its branch is merged by hand.

## What Changes
- **run-isolation**:
  - The harvest stages through a scratch index with Faro's clone as git dir, as before. It refuses a passed limit before writing any object. After staging it refuses a recorded gitlink and a changed protected path. It writes the commit with `commit-tree`, scans that commit, and creates `refs/faro/out/<run>` only when the scan is clean. GC's existing clone prune collects what a refused harvest wrote.
  - The scanner runs `gitleaks git` over `<base>..<commit>` in Faro's clone and `gitleaks stdin` over the message. `gitleaks git` reads patches only, and the message is the agent's title and summary. Exit 0 is clean, the adapter's leak code is `secret_in_output`, anything else is `protocol_error`.
  - Protected paths are the repo contract's `[dev] protected_paths` alone, checked once at the harvest. Faro's floor, the Runner's entries, the read-only sub-mounts and the spelling refusal go. Protected path matching folds into the protected-paths requirement.
  - New: a harvest commit names each changed sensitive path (`.github/`, `.gitattributes`, `.gitmodules`, `.envrc`, `.vscode/`, `.devcontainer/`, `.claude/`, `.mcp.json`) in a `Faro-Sensitive` trailer, for the owner who merges it; a sensitive change never refuses.
  - The mount allowlist no longer names read-only protected paths.
  - OpenSpec cannot rename a scenario in place, and scenario headers name tests. So four requirements are removed and re-added under three new headings, as FR-11 was: Protected paths from the repo contract (absorbing Protected path matching), The harvest refuses before it records and The commit is scanned before its ref.
- **agent-turns**: the writable prompt names the protected entries and the check argv, with no read-only matches. It is re-added as What the writable prompt names.
- **work-types-and-roles**: FR-20 is re-added unchanged as Stage permissions within the role's ceiling. Only its writable-checkout scenario's test name changes, to `TestRwTurnMountsTheWholeCheckoutWritable`.
- **Contracts**: `job.v1` descriptions of `dev.protected` (the contract's list alone) and `dev.read_only` (always empty). The field stays, so stored jobs still decode. Regenerated with `make contracts` in the test commit.
- **No DDL.**
- **Known defects**: K-180, K-181, K-183 and K-184 close by deletion. K-182 stays: a refusal still names a path.

## Decisions
- **The commit is what is checked.** Paths come from the staged tree against the base: no ancestor, link or mode classification. A link is data in a branch the owner merges by hand. git itself never records a lowercase `.git` component.
- **Limits stay before any write.** They are the runaway guard (a committed `node_modules`): the listed changes and their sizes are read before `git add`.
- **The verdict is the exit code.** Faro passes its own leak code (`--exit-code`), so gitleaks' default leak code 1 is an error like any other non-zero status. No report is read or cross-checked. The refusal's reason is `secret` and it names no path.
- **Residual folded into X-60:** gitleaks reports a range git cannot read as clean (exit 0, "0 commits scanned"). The range is Faro's own fresh commit, so this is unreachable in practice.
- **Sensitive entries come from the composition root.** `.claude/` and `.mcp.json` are the CLI's own names, which archcheck keeps out of `worker` and `harvest`. `cmd/faro` hands the whole list to the worker as `Dependencies.SensitivePaths`.
- **Trailers, not a contract field.** `stage_output` stays `{repo_id, base, commit, ref}`. The owner sees the trailers in `git log` at merge. A later delivery summary can read them from the commit.

## Coder brief
Base: branch `simplify-harvest` at this change's test commit. Owner decision 2026-12-04, findings 2 and 3. Checkpoint: the combined review after every simplification change merges. Kill metric: the change's net line count (production and tests) must be negative; the target is at least 600 lines removed.

| AC | Behaviour | Spec scenario |
|---|---|---|
| AC-1 | One commit, create-only out ref, fixed identity and clock, ignored file and owner marker left out, workspace index untouched; one scan of that commit in Faro's clone before the ref exists | run-isolation: One commit |
| AC-2 | `no_change` on `done` with nothing written; no output on `blocked` | run-isolation: An unchanged tree |
| AC-3 | Limits refuse before any object is written | run-isolation: Limits |
| AC-4 | A nested repository, a moved tracked gitlink or a tracked file replaced by a nested repository: `harvest_refused(gitlink)` naming the path, no out ref | run-isolation: Gitlinks |
| AC-5 | A change under the contract's protected entries: `permission_violation(protected)` naming the path, no out ref; an anchored entry's namesake is recorded; e2e the run fails and its out ref goes | run-isolation: Protected paths |
| AC-6 | `.github/` and nested `.envrc` changes are recorded with one `Faro-Sensitive: <path>` trailer each, appended after the worker's trailers; e2e the run succeeds | run-isolation: Named, never refused |
| AC-7 | A key in a file or in the message, or the adapter's leak code: `secret_in_output(secret)`, no out ref, the key never in the error; e2e the run fails `secret_in_output` | run-isolation: Secrets |
| AC-8 | No scanner, missing executable, exit 3, exit 1, a failing port, a missing run directory: an error that is no refusal, no out ref; e2e `protocol_error` | run-isolation: No working scanner |
| AC-9 | The workspace's `.git/config` fsmonitor and filter run nothing | run-isolation: The workspace's own git config |
| AC-10 | The container mounts the whole checkout writable with nothing beneath it; the job's `protected` is the contract's list, `read_only` empty; the prompt names the protected entries and the argv | run-isolation: Mount plan; agent-turns: Prompt names the rules; work-types-and-roles: Writable checkout only |

API the tests assume (`acceptance/harvest/README.md` and `acceptance/step10/README.md` repeat it):
- **`harvest`**:
  - `Request` gains `Sensitive []contract.RelPath`.
  - `Refusal{Class, Reason, Path}`: `Item`, `ItemKind`, `Item`s and `Finding` go.
  - `SecretScanner` becomes `Scan(ctx, repo string, base, commit contract.GitSHA, message string) (leaked bool, err error)`; the harvest passes `Request.Clone` as `repo` and the final message.
  - Flow:
    1. `read-tree` the base into the scratch index.
    2. List the changes as now (`ls-files --others --exclude-standard --modified --deleted`, owner marker excluded) and `lstat` their sizes for the limits.
    3. `add --all`, then `write-tree`; an unchanged tree is `no_change` or nil, as now.
    4. `diff-tree -r -z --raw <base> <tree>`: a new mode `160000` is `gitlink`, a protected match is `protected`, and sensitive matches become trailers in git's path order.
    5. `commit-tree`, scan, then `update-ref` create-only.
  - Keep `MatchesProtected` and the any-prefix rule for both protected and sensitive entries.
  - Delete `classify`, `classifyOne`, `ancestorHidesPath`, `trackedBelow`, `hasGitComponent`, `escapesTree`, `readItems`, `readRegular`, `wrapPathRefusal` and `validateFindings`.
- **`adapters/gitleaks`**:
  - `New(binary)`; `Scan` runs `<binary> git --no-banner --redact --ignore-gitleaks-allow --exit-code 91 --log-opts=<base>..<commit> <repo>`, then `<binary> stdin` with the same flags but `--log-opts`, the message on stdin.
  - `cmd.Dir` is `repo`, never the workspace.
  - Exit 0 of both is clean, 91 of either is a leak; any other code or a start failure is an error naming the code and gitleaks' stderr.
  - Delete the scan directory, the report and `filterGitleaksEnv`.
- **`worker`**:
  - `Runner` loses `ProtectedPaths`; `worker/runnertest`'s fake and `adapters/claudecli` drop the method. Touch only those lines of `claudecli.go`: another branch edits that file.
  - `Dependencies.SensitivePaths []contract.RelPath` goes to `harvest.Request.Sensitive`.
  - Prepare publishes `dev.protected` = the contract's `protected_paths` and `dev.read_only` = `[]`.
  - The prompt lists the protected entries as paths whose changes fail the run, never as read-only mounts.
- **`worker/prepare/dev.go`**:
  - `ResolveDev` loses its `runnerProtected` parameter.
  - Delete `FloorProtectedPaths`, `firstUnmatchableProtectedPath` and `ProtectedReadOnly`, and their call in `worker/prepare.go`.
  - Another branch edits `worker/prepare` (dirs, temp, integrity): stay in `dev.go` and those lines.
- **`adapters/podman/launch.go`**: delete the `job.Dev.ReadOnly` volume loop and nothing else; another branch edits this file.
- **`cmd/faro`**: `payload.go` sets `SensitivePaths` to `.github/`, `.gitattributes`, `.gitmodules`, `.envrc`, `.vscode/`, `.devcontainer/`, `.claude/`, `.mcp.json`.
- **Docs**: none beyond this change; `docs/status.md` already drops K-180, K-181, K-183 and K-184.

Must not:
- Edit `acceptance/`, `tools/`, `testdata/`, `contracts/`, `openspec/` or any `*_test.go`. Report a wrong test with evidence in `questions`.
- Use regex or SQL `LIKE`.
- Run claude, codex, gemini, agy or any agent CLI (gitleaks and openspec are fine).
- Open `.env`, `~/dev/services/_secrets` or `~/.config/faro/*`.
- Cite review, AC or K ids in production comments.
- Archive this change.

Done when plain `make check` is green three runs in a row. Commit in logical pieces and push.

**Edited before archive (2026-12-04):** `simplify-containers` re-adds *One rootless container per agent run* with the mount allowlist below, so this change no longer modifies it.

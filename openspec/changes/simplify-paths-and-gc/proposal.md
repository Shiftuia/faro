# Change: simplify-paths-and-gc

## Why
The owner's rule of 2026-12-04: agents already run on the owner's single-user host with open internet, so Faro adds only the 80/20 on top. The owner approved four cuts from the review of over-built defences:
- **Read-only checkouts.** The SHA-256 snapshot taken before and after an `[ro]` run defends a kernel `:ro` bind mount that a capability-less, non-root process cannot bypass. It also reads every checkout twice per run.
- **Run paths.** The walk that refuses a symlinked ancestor and makes levels one at a time defends the owner's own configured roots. It breaks macOS `/tmp` and feeds two GC defects.
- **Temp dir.** The hashed name, the collision scan and the fallback into the run directory under inode pressure cover a case never observed. The fallback dir is never collected (K-166).
- **GC.** The descriptor walk with `openat(O_NOFOLLOW)` and `unlinkat` bookkeeping defends against a link swapped in while GC runs, but GC only touches runs that ended days ago. It accounts for about 270 lines and six open defects; K-164 and K-165 come from it.

## What Changes
- **run-isolation**:
  - *Run paths and ownership* becomes *Run paths under resolved roots*. `faro serve` makes the three roots and resolves their links once at load. Prepare uses `os.MkdirAll` below them, and keeps only the rule that it never takes a dir another run's `.faro-owner` names. `TMPDIR` is a new `t…` dir from `os.MkdirTemp` in `temp_root`, with its marker. Failing to make it ends the run `spawn_error`, with no fallback.
  - *Read-only checkouts (FR-58)* becomes *Read-only checkouts by mount*: the `:ro` mount is the only guard.
  - *Retention and GC (FR-83, NFR-22)* becomes *Retention and GC from the records*. Candidates still come from the database. Each recorded dir must lie lexically under its resolved root, and its `.faro-owner` must name the run. GC removes it by path (`filepath.WalkDir` adds owner write to directories, then `os.RemoveAll`), counts and logs each failure, and fails `unavailable` if there was any.
  - Out-ref GC and the clone prune are unchanged.
  - The three requirements are re-added under new headings because OpenSpec cannot drop a scenario in place. Their ids are kept.
- **Tests**: those of the deleted defences go: refused symlinked ancestors and run dirs, the foreign temp fallback under inode pressure and its seccomp fixture, the checkout snapshot and the fake Podman's mutation hook, and GC's link, marker-link, partial-removal, retry, nested-marker, mode and linked-root cases. New tests cover a run and GC under linked roots, a temp dir Prepare cannot make and a recorded path outside its root; the lifecycle test accepts any `t…` temp name.
- **No contract, DDL or migration change.**

## Decisions
- **Where roots are resolved.** Roots are resolved in `faro serve`, not in `config.Load`, because the loader also validates example configs whose roots do not exist on the machine. `config.ResolveRoots` makes each root (`0700`) and returns the config with each one resolved. `serve` calls it once, where it now makes `run_root`, and every later reader gets the resolved config.
- **A path outside its root is skipped, not counted.** Paths stay as before: a run records paths derived from the resolved roots. A row naming a path outside its root comes from a moved root or a hand edit. Counting it would fail every later GC.
- **The temp dir's path is recorded.** A random name cannot be derived again, so Prepare records it in the run dir. Start, report and the payload read it from there.
- **Residuals.** These stay as Known defects:
  - K-162: a removal that fails part-way can take the marker with it, and later GCs skip the rest.
  - K-163: a failed tree counts once.
  - K-170: rw-main ignores the contract's `temp_root`.
  - K-181: the harvest's scan copies (harvest simplification).
  - K-82: a test's literal path compare on macOS. Because of it, the AGENTS.md macOS `TMPDIR` trap stays.

## Coder brief
Base: branch `simplify-paths-gc` at this change's test commit. Checkpoint 2026-12-11. Kill metric: production code under `worker`, `worker/prepare` and `maintenance` must shrink by at least 400 lines net; if it shrinks less, or a test outside this change's list fails, stop and report before patching further.

| AC | Behaviour | Spec scenario |
|---|---|---|
| AC-1 | `config.ResolveRoots` makes and resolves `run_root`, `workspace_root` and `temp_root`; `faro serve` applies it once and uses the result throughout; a run under linked roots succeeds under their targets and GC removes it there | run-isolation: Linked roots |
| AC-2 | Prepare makes dirs with `os.MkdirAll`; the per-level link walk is gone; the workspace marker rules stay (claim before `job.json`, never another run's dir) | run-isolation: R-7 Prepare cut short |
| AC-3 | The temp dir is `os.MkdirTemp(<temp root>, "t")` plus marker, made once in Prepare and its path recorded; any failure is `spawn_error` before any unit with nothing made in the run dir | run-isolation: R-7 Prepare cut short |
| AC-4 | The checkout snapshot and its post-turn comparison are deleted; a read-only stage still mounts its checkout `:ro` | run-isolation: Read-only mount |
| AC-5 | GC checks each recorded dir lexically under its resolved root and its marker, removes it with `WalkDir` (owner write on directories) then `os.RemoveAll`, removes raw logs by path, counts and logs each failure and continues; a path outside its root is left uncounted; out refs and the clone prune unchanged | run-isolation: GC; Read-only trees; A failed removal; Outside its root; Out refs go with their run: GC |
| AC-6 | `make check` green three runs in a row; production lines net negative per the kill metric | — |

Packages and files:
- **`config`**: add `ResolveRoots(cfg contract.Config) (contract.Config, error)`. Its error names the field. The step8 suite calls it directly.
- **`cmd/faro`** (`serve.go`): call `config.ResolveRoots` in place of the `MkdirAll(run_root)`, before `openStore`, and use the returned config from there on.
- **`worker/prepare`**:
  - Delete `integrity.go`.
  - In `dirs.go`, delete `realDir`, `IsDir`, `areDirs` and `OwnDirs`, replacing them with `os.MkdirAll(dir, 0o700)` and `os.Stat` checks. Keep `ClaimWorkspace`, `OwnsWorkspace`, `claim` and `readOwner`.
  - In `temp.go`, replace the hashed names, the collision scan and the fallback with `os.MkdirTemp` plus `claim`, the path recorded beside the temp-root record (`tempFile`). `TempDir` for a prepared run reads that record and checks the marker.
- **`worker`**: delete `integrity.go`, and the `SnapshotWorkspace` and `CheckoutClean` calls in `prepare.go` and `exec.go` (and any `permission_violation` they alone produced). Follow the `prepare` API changes in `exec.go`, `start.go`, `report.go`, `collect.go` and `startup.go`.
- **`maintenance`** (`gc.go`):
  - Delete `openRootNoLinks`, `walkNoLinks`, `blocked`, `removeReadOnlyTree`, `emptyDir`, `removeTreeEntry`, `addOwnerWrite` and the descriptor `readOwner`.
  - Add a lexical under-root check (`filepath.Rel` on cleaned paths, never the root itself, never `..`), a marker read (`os.Lstat` regular, then `os.ReadFile`), `WalkDir` with `os.Chmod(mode|0o200)` on directories, then `os.RemoveAll`.
  - Raw logs: `os.Lstat` regular, then `os.Remove`.
  - Drop `golang.org/x/sys/unix` from `maintenance` if unused.
- **AGENTS.md**: drop "In run dirs never `MkdirAll`;" from its trap line. Keep the macOS `TMPDIR` trap (K-82 is still open).
- **`docs/status.md`**: delete only the lines of K-164, K-165 and K-166, one-line removals; Randy merges the rest of status.
- After merge: a real research task and `faro maintenance gc` on the host give the evidence.

Must not:
- Edit `acceptance/`, `tools/`, `testdata/`, `contracts/`, `openspec/` or any `*_test.go`. Report a wrong test with evidence in `questions`.
- Touch `harvest/`, `adapters/gitleaks`, `adapters/podman`, `adapters/claudecli` or the protected-path code (`worker/prepare/dev.go`): other branches change them now.
- Use regex or SQL `LIKE`.
- Run claude, codex, gemini, agy or any agent CLI (openspec is fine).
- Open `.env`, `~/dev/services/_secrets` or `~/.config/faro/*`.
- Cite review, AC or K ids in production comments.
- Archive this change.

Done when plain `make check` is green three runs in a row. Commit in logical pieces and push.

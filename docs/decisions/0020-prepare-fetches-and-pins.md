# 0020 Prepare fetches and pins each repo; the worker checks it out of its clone

## Context
Read-only workspaces are checkouts of `origin/main` in a directory that holds the run's owner file (ADR 0019), where nothing fetched, an earlier `.git` was reused by presence alone and the checkout port carried no pin (K-42, K-44, K-46).

## Decision
- Prepare of a `ro-main` or `ro-main-set` workspace fetches each repo's main branch into a private ref of the run, `refs/faro/pin/<run id>`, then reads that ref once. Prepare refuses a destination that already exists, symbolic or not, and leaves it, so a fetch cannot move a branch or `origin/<main>` of the clone. Config load refuses glob characters in `main_branch`. The checkout port takes these pins and the repo contracts are read at them.
- A fetch has its own limit, `timeouts.git_fetch_s`: over it the run fails `git_fetch_timeout`, retried as a `spawn_error` is. Any other fetch failure is `spawn_error`. A stale ref is never used instead. Fetches of one clone take turns in the daemon.
- A fetch moves only its destination ref: an empty `--refmap=` drops the clone's own mappings, and `--no-prune`, `--no-prune-tags` and `--no-write-fetch-head` keep the clone's pruning settings and `FETCH_HEAD` out of it. Prepare removes its pin with `update-ref --no-deref -d` on every exit, and daemon startup removes leftover pins before dispatch. Config load refuses a `git_fetch_s` that a duration cannot hold.
- `worker.RepoCheckout` makes a detached worktree at the pin, in a set under `<workspace>/<repo id>`. It is added in a staging directory with a fresh name beside the owner file, its `.git` moved up and that one registration's backlink rewritten, one at a time per daemon. A repo tracking `.faro-owner` is refused.
- A checkout is never reused or repaired. Each attempt is a new run with a new workspace path; Prepare discards what its own path holds, with the one registration it recorded for the repo in the run directory (`checkout.json`), and only if that registration holds a `faro-owner` marker naming the run; the name `.` is refused. A registration that merely names the run's paths, or an interrupted add's, is not Faro's and stays. No other registration is touched: no repair, no prune, no automatic git maintenance.
- A `worktree` (vault) checkout is refused until the vault lane builds it.
- A repo `temp_root` is relative to `server.temp_root` and may not leave it. Only the primary repo's applies. Every execute repo's contract is validated; a repo without one declares nothing. Prepare records the choice in the run dir, which every later reader uses.
- A path with a link anywhere on it is refused, except a link directly under `/`, which only the host's administrator makes (macOS `/var`).

## Consequences
A read-only run needs its remotes reachable, with credentials the clone's own config or ssh's supplies: git reads no user or system config. Configured roots must name real paths. Temp dirs can nest under `server.temp_root`, so GC (step 13) has to look below it. Stale registrations stay until GC drops them. git code moves to `workspace` and `gitx` when the vault lane needs it too. The link checks are not atomic against a directory swapped during a run.

## Status
Active

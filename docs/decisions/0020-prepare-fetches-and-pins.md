# 0020 Prepare fetches and pins each run checkout

## Context
Prepare needs a fresh, pinned checkout owned by the run. Reusing a checkout by presence alone could run against stale content.

## Decision
- Prepare of a `ro-main` or `ro-main-set` workspace fetches each repo's main branch into a private ref of the run, `refs/faro/pin/<run id>`, then reads that ref once. Prepare refuses a destination that already exists, symbolic or not, and leaves it, so a fetch cannot move a branch or `origin/<main>` of the clone. Config load refuses glob characters in `main_branch`. The checkout port takes these pins and the repo contracts are read at them.
- A fetch has its own limit, `timeouts.git_fetch_s`: over it the run fails `git_fetch_timeout`, retried as a `spawn_error` is. Any other fetch failure is `spawn_error`. A stale ref is never used instead. Fetches of one clone take turns in the daemon.
- A fetch moves only its destination ref: an empty `--refmap=` drops the clone's own mappings, and `--no-prune`, `--no-prune-tags` and `--no-write-fetch-head` keep the clone's pruning settings and `FETCH_HEAD` out of it. Prepare attempts pin deletion on exit with `update-ref --no-deref -d`. Startup sweeps leftover pins before dispatch. Deletion failures are logged, and an earlier fetch can outlive the sweep. Config load refuses a `git_fetch_s` that a duration cannot hold.
- Prepare supplies the pin to a checkout independent of the source clone’s worktree administration (step 10, ADR 0026). A set uses `<workspace>/<repo id>`. A repo tracking `.faro-owner` is refused.
- Each attempt gets a fresh checkout at its own workspace path. Prepare discards only contents it owns and refuses the registration name `.`. For existing linked checkouts, ownership requires the registration recorded in `checkout.json` and its matching `faro-owner` marker. Unrecorded and foreign registrations stay untouched.
- A `worktree` (vault) checkout is refused until the vault lane builds it.
- A repo `temp_root` is relative to `server.temp_root` and may not leave it. Only the primary repo's applies. Every execute repo's contract is validated; a repo without one declares nothing. Prepare records the choice in the run dir, which every later reader uses.
- A path with a link anywhere on it is refused, except a link directly under `/`, which only the host's administrator makes (macOS `/var`).

## Consequences
A read-only run needs its remotes reachable, with credentials the clone's own config or ssh's supplies: git reads no user or system config. Configured roots must name real paths. Temp dirs can nest under `server.temp_root`, so GC (step 13) has to look below it. Stale registrations stay until GC drops them. git code moves to `workspace` and `gitx` when the vault lane needs it too. The link checks are not atomic against a directory swapped during a run.

## Status
Active

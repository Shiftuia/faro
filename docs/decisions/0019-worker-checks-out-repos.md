# 0019 The worker checks repos out of its clones; a repo temp root stays under the server's

## Context
Read-only workspaces need a checkout of pinned `origin/main` in a directory that already holds the run's owner file, and a repo's `temp_root` is a relative path with no stated base (K-26). The planned `workspace` and `gitx` packages are not built.

## Decision
- `worker.RepoCheckout` makes `ro-main` and `ro-main-set` workspaces: a detached worktree of each clone at its `refs/remotes/origin/<main>`, in a set under `<workspace>/<repo id>`. Nothing fetches.
- git adds a worktree only to an empty directory, so it is added beside the owner file, its `.git` moved up and repaired, one at a time per daemon. A repo tracking `.faro-owner` is refused.
- One Prepare resolves each ref once; the checkout and the contract read that commit.
- A checkout never prunes the clone, which would drop registrations that are not the run's. A link an earlier attempt left is kept.
- A `worktree` (vault) checkout is refused until the vault lane builds it.
- A repo `temp_root` is relative to `server.temp_root` and may not leave it. Only the primary repo's applies. Every execute repo's contract is validated; a repo without one declares nothing. Prepare records the choice in the run dir, which every later reader uses.
- A path with a link anywhere on it is refused, except a link directly under `/`, which only the host's administrator makes (macOS `/var`).
- Amended: no checkout is reused or repaired. Each attempt is a new run with its own workspace path, and Prepare discards only what that path holds, with the clone's registrations of it.
- Amended: the worker writes the moved worktree's backlink itself and never runs `git worktree repair`, which also rewrites links for worktrees it was not asked about.

## Consequences
A clone is as fresh as whatever last fetched it (K-42). Configured roots must name real paths. Temp dirs can nest under `server.temp_root`, so GC (step 13) has to look below it. Stale registrations stay until GC drops them. git code moves to `workspace` and `gitx` when the vault lane needs it too. The link check is not atomic against a directory swapped during a run.

## Status
Superseded by 0020

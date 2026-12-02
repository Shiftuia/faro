# 0020 Each attempt fetches and pins a fresh checkout

## Context
A workspace's presence does not prove its source revision, and a run's Git must not act on the user's configuration.

## Decision
Prepare fetches the declared remote and branch into a run-private pin ref and gives each attempt a fresh independent checkout at that pin; the repo contract is read there. Git ignores user and system config, hooks and prompts; only clone and fetch receive the configured trusted credential helper. Pin cleanup is best effort and startup sweeps leftovers.

## Why not the alternative
Reusing or repairing a checkout can silently run stale or half-prepared content. Inheriting the user's Git config lets hooks, helpers and rewrites act inside a run.

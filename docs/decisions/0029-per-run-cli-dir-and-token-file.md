# 0029 Per-run CLI directory and a turn-scoped token

## Context
A shared account home crosses run boundaries, and installing skills into a checkout collides with tracked skill links.

## Decision
Each run gets a private `<run dir>/cli` with its skills read-only; no account home is mounted. The account is an owner-only `token_file`, validated at load and before each turn, whose value reaches only that turn's `podman exec` environment.

## Why not the alternative
A shared home leaks state and races across runs. Container-wide `--env`, an env file or settings persist the secret where `podman inspect`, logs or a crash leave it.

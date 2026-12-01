# 0029 Per-run CLI config directory and account token file

## Context
Mounting a shared host account home into each container leaves transcript symlink-swap races across runs (K-81), and installing role skills into a repo checkout collides with tracked `.claude/skills` symlinks (such as `hostres` and `faro`).

## Decision
- **Per-run CLI dir.** `Prepare` creates `<run dir>/cli` (`0700`) and `<run dir>/cli/skills` (`0700`) inside Faro's own run directory. Role skills are materialized into `<run dir>/cli/skills/<id>/...` (never into the repo checkout, so a checkout's own `.claude/skills` symlink loads unchanged). Containers mount `<run dir>/cli` read-write and `<run dir>/cli/skills` read-only, set `CLAUDE_CONFIG_DIR=<run dir>/cli`, and never mount an account home. Transcripts are read from `<run dir>/cli/projects/...`, and `manifest.json` records `cli_home` as `<run dir>/cli`.
- **Token file.** Routing accounts replace `credential_home` with `token_file` (and `job.v1` replaces `account_home` with `token_file`; no compatibility code, ADR 0028): an existing, owner-only `0600` regular file (no symlink) holding one `CLAUDE_CODE_OAUTH_TOKEN=<value>` line, validated at config load and re-validated before each turn without ever echoing its value.
- **Container credential delivery.** Pass `--env CLAUDE_CODE_OAUTH_TOKEN` (bare name, no `=<value>`) on `podman exec` only, with the validated value injected into that `podman exec` subprocess's `cmd.Env` (never on `podman create` and never as a temp env-file). `podman create --env` or `--env-file` would persist the secret in container `Config.Env` visible to `podman inspect` of a running or stopped container, and a temp file could survive `SIGKILL`; `podman exec --env NAME` keeps the value out of argv, `podman inspect`, systemd unit env, logs, run dir, events and API responses.

## Consequences
Closes K-81's shared-home link-swap surface and unblocks research runs against repositories that track `.claude/skills` symlinks. Every existing test and host config moves directly to `token_file` with no fallback path.

## Status
Active

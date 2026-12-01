# 0030 Pilot host boundaries use explicit config and observed state

## Context
The first deployed research task exposed Git credentials and clone setup, broker event ownership, Unix owner identity, CLI dispatch and the user manager's executable search path.

## Decision
- Prepare creates a missing clone at the configured path and fetches its configured branch from the declared remote. Git still ignores global and system configuration and disables hooks and interactive prompts. Only remote fetch and clone receive the optional trusted per-host credential helper.
- The daemon resolves and validates each executable it entrusts to systemd once on startup. An explicit absolute setting takes precedence over lookup on its own PATH. The unit argv carries absolute executable paths.
- First broker subscription starts at the current head. Only warnings or alerts about Faro's own leases and host-wide conditions relevant to admission produce Faro import records and notifications. Other frames still advance the durable cursor. Reconnect and history rollback keep their existing fencing and deduplication.
- The same-UID Unix peer uses the configured human owner actor under the socket policy in ADR 0024. One command table drives top-level CLI dispatch and help. Only explicit `faro serve` runs the daemon.

## Consequences
The deployed configuration can name a Git helper and the owner actor without adding bearer clients. Broker history accumulated before a deployment's first cursor produces no notifications. The service manager can start even when its PATH omits the launcher's directory.

## Status
Active

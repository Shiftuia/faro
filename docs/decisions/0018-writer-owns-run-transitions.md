# 0018 The writer owns run transitions; a daemon start is crash-only

## Context
Stop, start and recovery reports raced, capacity was released on a claimed stop, and recovery attached to a dead daemon's units.

## Decision
Only the writer transaction commits a run transition, on the facts it reads; a report those facts no longer allow writes nothing. A `stopping` run releases capacity only after `stage_run.unit_quiesced`. A daemon start is crash-only: collect a complete valid result, otherwise drain the unit, end the run `lost` with `daemon_restart` and retry in a fresh workspace.

## Why not the alternative
Reattaching to units or releasing on a stop claim assumes evidence a new daemon lacks. Payload admission through a wrapper channel adds a new authenticated surface for a rare window.

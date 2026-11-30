# 0015 The resource broker is a port; hostres is one adapter

## Context
Hostres words and types had reached the core, engine, store, DDL and API, so replacing the broker, or running without one, meant rewriting all of them. Dima requires that neither breaks Faro.

## Decision
- Faro owns the port `broker`: request, observe, release; status `waiting|held|lost|ended` with a Faro reason; a journal for adapters that follow their broker. `adapters/hostres` alone imports hostres and maps its states. A rule about one broker (rollback detection) is adapter behaviour that reports `lost`.
- Everything broker-specific is the adapter's opaque `broker_ref`. Core, engine, store, DB, API and schemas speak port words; a stage job names a resource profile and the adapter sizes it.
- Config selects `broker: hostres | none | fake` (`fake` for tests). The engine wires the in-process brokers, the composition root an adapter, and `Engine.Run` drives the port. A second fake broker, archcheck and a vocabulary test prove the boundary in `make check`.
- A reference keeps its adapter's bytes; a worker's report names it as a JSON value. A broker's final refusal of a request is the port error `ErrRefused`, and the run ends `spawn_error`.
- The adapter takes statuses, exit codes, versions and limits from the broker module's exports. Faro keeps its own wall-budget maximum and actor-name rule, because the core cannot import them.
- Schemas and DDL changed in place within `v1` before the first deployment (ADR 0009).

## Consequences
The submit intent of ADR 0006 now lives in `broker_ref` as session and request ids; its rules, and ADR 0007 and ADR 0008, hold for the adapter. `capacity_lost` replaces the stop cause ADR 0005 names. Per-reason broker waits stay inside the reference. A changed adapter profile table does not change stored requests. A new broker is an adapter, a config value and its vocabulary; a port too narrow for it changes here first. Changing the broker of a populated database is unsupported while only fresh databases are.

## Status
Active

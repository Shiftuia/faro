# 0030 Every replaceable dependency is a port with a conformance suite

## Context
Dima's standing requirement is that Faro can try a new tool without rewriting it: another resource broker, another agent CLI, another delivery target or tracker, another place to run work. ADR 0015 did this for the broker, but the first live run and the 2026-12-01 audit found concrete tools inside generic code: the run unit calls the `hostres` binary directly, the container runtime knows only `claude`, the core names the `second-brain` vault, and a new work type needs core and DDL edits.

## Decision
- **Ports.** Each of these is a Faro-owned port; only its adapter names the concrete tool:
  - `Broker`: capacity and placement, including how a run is started inside a hold (no broker binary in launcher argv).
  - `Runner`: one agent CLI turn (argv, auth, stream parsing, usage, transcript). Claude, Codex and Antigravity are adapters; the container runtime is runner-agnostic.
  - `Deliverer`: where a result goes (vault today; a PR or a tracker later), named in the work-type declaration, never in `core/`.
  - `ExecutionHost`: where a container or test run executes. One adapter ("this host") until a second host exists.
  - Notifier, task intake from an external tracker and others follow the same rule when they are built.
- **Work types are data.** A new work type is a declaration, a result schema, a role and tests. Stage guidance, the delivery target and the result validator come from the declaration and the generator. Core code and DDL never name a work type or result schema.
- **Proof.** Every port has one conformance suite that every adapter passes, and a second adapter (a test fake, or a real one) runs it in `make check`. Archcheck and the vocabulary test keep tool names out of core, engine, store, DB, API and schemas.
- **No speculative adapters.** A port is cut where a second implementation is realistic; its second real adapter is built when there is a real need, not before.

## Consequences
The extensibility step (`docs/status.md`) implements this before Ф4. A port too narrow for a new adapter changes here first. ADR 0015 stays the broker's detailed record.

## Status
Active

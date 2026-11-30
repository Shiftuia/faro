---
name: architecture
description: Use when adding or moving a package, changing who may import whom, adding a dependency on an external system, designing or changing a port or an adapter, or when tools/archcheck, the vocabulary test, go-arch-lint or depguard fails.
---
# Architecture

The rules are in `docs/SPEC.md` ("Components and boundaries", "Resource broker (port)", "Adapters") and ADR 0015. This skill is the working map.

## Layer map
| Layer | Packages | May import, inside the module |
|---|---|---|
| Contract | `contract` | nothing |
| Decoding | `contract/decode`, `contracts` | `contract`, `contracts` |
| Ports | `broker` | `contract` |
| Pure core | `core/graph`, `core/task`, `core/ops`, `core/queue`, `notify` | `contract`, `broker`, lower `core` packages |
| Engine | `engine` | core, `notify`, `contract`, `contract/decode`, `broker`, `store` |
| Storage | `store`, `db` | `contract`; only `store` touches SQLite |
| Edges | `api`, `dispatch`, `config`, `roles`, `worktype` | see `.go-arch-lint.yml` |
| Worker | `worker` | `broker`, `contract`, `contract/decode`; the engine reaches it only through its `State` interface |
| Adapters | `adapters/<system>` | its port (`broker`, or `worker` for a CLI runner), `config`, `contract`, `contracts`, `contract/decode`, the system's modules |
| Client | `cli` | `contract`, `contract/decode`; it speaks HTTP and never imports `engine`, `store` or `api` |
| Composition | `cmd/faro` | everything; the only importer of adapters (go-arch-lint lists what it uses today) |

## External systems only behind a Faro-owned port
Faro must keep working when an external system is replaced by another one, or by nothing.

- A port is a small package in Faro's words (`broker`; the worker's `Process` is the port of a CLI runner, `adapters/claude`): typed Faro values, Faro statuses and reasons, Faro errors. What only one system understands crosses it as an opaque document that only its adapter reads (`broker_ref`).
- The adapter alone imports the system's modules and maps its states, errors and identifiers to the port's. Statuses, exit codes, versions and limits come from the system's exports, never from copies of its prose.
- Engine, core, store, DB, API and schemas speak port words only: no field, column, enum value, alert kind or message names a system or its concepts. The config selector and an adapter's settings table are the exception.
- A rule specific to one system (how it detects a restored database, say) is adapter behaviour that reports through the port.
- Prove the port with a second implementation that shares no code with the first (the fake in the boundary acceptance), and give "none" an implementation where the system is optional (`broker.NewNone`).
- An adapter that follows its system on its own writes through a journal interface the port declares and the engine implements, with every read/apply boundary fenced (ADR 0010).
- Names of people and agents are data from config or from the caller, never code, schema or DDL.

## Enforcement
All of it runs in `make check`.

| Check | Holds | Rules live in |
|---|---|---|
| archcheck | core's whole dependency closure; engine's direct imports; only `adapters/hostres` imports the hostres module; only `cmd/faro` imports `adapters` | `tools/archcheck/archcheck_test.go` (an invalid fixture module proves the rules fire) |
| vocabulary | broker words and person or agent names in Go of `core`, `engine`, `store`, `api`, SQL of `db`, top-level JSON and YAML of `contracts`, alert and event kinds | `acceptance/boundary/vocabulary_test.go` |
| go-arch-lint | component edges of every package | `.go-arch-lint.yml` |
| depguard | core purity, no regex package, no broker module in `contract` | `.golangci.yml` |

- A new package is added to `.go-arch-lint.yml` in the same commit.
- go-arch-lint's deep scan is off for `engine` and `adapterHostres` only: the composition root injects each into the other behind `broker` ports. Their imports stay checked.
- A new adapter needs its own reserved-import rule and vocabulary; those test files belong to the test author (ADR 0013).
- The vocabulary test splits identifiers into words, so `HostresRef` and `hostres_ref` both match. In Go, the word `slice` counts only as the broker field name.

## Where to look
The resource-broker skill for the port and the engine's side; the hostres-adapter skill for the one adapter.

# 0001 Go, one SQLite writer and a pure core

## Context
shuffler v1 (25k lines of Python) decided from prose with about 40 regexes, split state across stores and had a 38-module import cycle.

## Decision
Faro is one static Go binary over SQLite WAL with sqlc and goose. One engine loop is the only writer: each input commits with its derived events and outbox rows in one transaction. Decisions are made by pure `core/*` packages that import no IO, clock, randomness or DB, behind enforced package boundaries (`go-arch-lint`, depguard, forbidigo, `exhaustive`). Every side effect is an outbox command run by an idempotent adapter.

## Consequences
Replays are byte-identical and recovery is "intent, probe, one event". Rejected: refactoring the Python, TypeScript and Rust (static binary, `exhaustive`, agent iteration speed), and Postgres, Temporal, Restate or DBOS (a second writer or replay mismatches).

## Status
Active

# 0001 Go, one SQLite writer and a pure core

## Context
shuffler v1 decided from prose, split state across stores and had an import cycle. Most later defects sat where state was read in one place and applied in another.

## Decision
Faro is one static Go binary over SQLite WAL. One engine loop is the only writer: each input commits with its derived events and outbox rows in one transaction, and a write that depends on observed facts compares them inside that transaction. Pure `core/*` packages make the decisions; every side effect is an outbox command run by an idempotent adapter.

## Why not the alternative
Refactoring the Python keeps decisions on prose. Postgres, Temporal, Restate or DBOS add a second writer or replay mismatches. Applying a read in a later transaction reopens the read/apply race that one writer closes by construction.

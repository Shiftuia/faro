# 0025 One CLI protocol package behind the runner seam

## Context
Faro runs the Claude CLI both directly and inside a container, and its wire protocol (argv, environment, stream, watchdogs, cost) must not leak into the worker.

## Decision
`internal/claudecli` holds that protocol once; the host process adapter and the container runtime both use it without importing each other. Only typed terminal-event fields classify a turn, and the stage-run record is the source of truth for cost.

## Why not the alternative
A copy of the protocol per adapter lets the two disagree on one stream. A cost ledger beside the CLI commits apart from the record and can lose or repeat a charge.

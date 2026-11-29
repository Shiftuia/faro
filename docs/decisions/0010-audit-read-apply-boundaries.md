# 0010 Audit every read/apply boundary

## Context
Most defects found in steps 3 to 7 sat where state was read in one place and applied in another: a snapshot taken before a competing commit, a reply applied after a reset, a claim selected before a cancel.

## Decision
Every design, spec, test gate and review audits each boundary where state is read in one place and applied in another, and prefers designs where nothing can change between the read and the apply by construction (one writer transaction, a fenced write comparing the facts observed). The same class of finding in two consecutive review rounds stops fix rounds: the step gets a design review before any further patch (within the round cap of ADR 0011).

## Consequences
Acceptance tests probe both commit orders at the real boundary (SQLite hooks, held transports, barriers) rather than only sequential paths.

## Status
Active

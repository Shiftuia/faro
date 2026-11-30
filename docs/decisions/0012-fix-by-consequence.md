# 0012 Fix by consequence, not by rarity

## Context
Reviews tagged many findings as rare environment failures or odd boundary inputs; fixing each with bespoke recovery code multiplied machinery.

## Decision
Silent corruption is always fixed, however rare. A rare environment failure is handled by generic crash-only restart; an odd boundary input by one general fail-closed check. Reviewers tag every finding `realistic` or `exotic`. A verification round that finds only exotic defects without silent corruption records them in the failure register of the failure-triage skill and the step merges. Critical steps merge only after Codex `accept` or Dima's explicit acceptance.

## Consequences
The register lists what is handled generically and what a specific fix would take; a fixed entry leaves its regression test behind.

## Status
Active

# 0032 The Deliverer port carries a deliver job, with no worktree

## Context
ADR 0030 named Deliverer a port but built none: a deliver job fell through to the agent runner, and `deliver_target` was a fixed `vault` enum core itself switched on.

## Decision
`worker.Deliverer` puts one stage result at the target a declaration names; `Exec` hands a deliver job to it directly, never to Process or an AgentRuntime. `deliver_target` is an opaque key resolved to an adapter in `cmd/faro`'s payload registry; `deliver_repo` names the configured repo whose lease the run holds. The job's generic `deliver_spec` carries the latest succeeded non-deliver run's stored result, verbatim, and the registry's declared remote. Its workspace kind is `dir`; Prepare only makes sure the target's clone exists.

## Why not the alternative
A worktree needs a working tree checked out before delivery, which a commit-and-push adapter never reads; keeping it carries an unused checkout into every delivery.

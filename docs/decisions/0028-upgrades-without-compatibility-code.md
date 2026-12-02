# 0028 Upgrades without compatibility code

## Context
A new version can make in-flight work, queued tasks or the schema incompatible, and finished tasks matter only for statistics and retrospectives.

## Decision
Drain before replacing the daemon. A queued task pinned to a retired work-type version closes `superseded` and is resubmitted on the current one. Finished history is read-only. Additive schema changes are forward migrations; a breaking change needs the owner's approval each time, as a migration or an epoch reset.

## Why not the alternative
Compatibility branches keep old execution paths alive for work the owner can simply resubmit.

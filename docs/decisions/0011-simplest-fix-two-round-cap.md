# 0011 Simplest fix, fix by consequence, two review rounds

## Context
Hardening by adding machinery per finding did not converge: each fix opened a new race, and rare findings got bespoke recovery code.

## Decision
Reuse an existing primitive (idempotent retry, crash-only restart, a fail-closed check, a lookup) before adding a mechanism. Fix silent corruption however rare; meet a rare environment failure with crash-only restart and an odd input with one fail-closed check. A finding names its reachable actor or input under the single-user threat model and whether it blocks the phase exit. A step gets at most two review rounds; residue goes to `docs/status.md`. A class repeated in two consecutive rounds or fix chains stops patching for a design review.

## Why not the alternative
Open-ended patch rounds cost more than the rare defects they chase and hide the same hazard behind more machinery.

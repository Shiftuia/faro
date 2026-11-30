# 0011 Simplest fix first; two review rounds per step

## Context
Paper hardening before step 4 added machinery per finding and did not converge; review rounds kept finding defects in the machinery itself.

## Decision
Before adding a mechanism, check whether an existing primitive closes the finding: an idempotent retry, crash-only restart, a fail-closed boundary or an existing lookup. A new mechanism needs a written reason why none does; reviewers propose the simplest fix, remove redundant machinery and rank their findings. Every step gets at most two review rounds (one review and one verification; design-only rounds count). Remaining material risk goes to the failure register, `docs/status.md` or Dima.

## Consequences
Steps merge with recorded residue instead of open-ended rounds; the residue is visible in status.

## Status
Active

> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3d: re-enable QF1001

Work on branch f3-step3. Amendment 3c fixed the two QF1001 hits in acceptance/step3 and made the step-1 lint fixture deterministic. Now:
- Remove the `-QF1001` exclusion from .golangci.yml and fix any QF1001 hit outside acceptance/.
- Do not edit acceptance/.
- Run go clean -testcache, then make check three times in a row; all three must pass.
- Commit and push f3-step3.

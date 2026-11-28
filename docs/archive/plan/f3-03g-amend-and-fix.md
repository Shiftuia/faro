> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3g/3h: close verification 0008

Input: `docs/reviews/0008-f3-step3-fix-verification.md`. The orchestrator's decisions:

- **R4-1 (major).** Option pairing becomes a structured member of `x-faro-gate-kinds`, for example `failure.options.extend_budget.requires: ["extend_budget_s"]`, plus an explicit boolean `agent_default` where needed. Nothing may be derived from `note` text. Also remove the `<...>` sentinel heuristic. The generator fails closed on unknown members.
- **R4-2.** Agent option ids must satisfy the `common.v1` key rule (byte loop, no whitespace or control characters). A failure goes to `invalid_output`.
- **R4-3.** An agent option id equal to a fixed option id (for example `cancel`) is `invalid_output`.
- **R4-4.** A `limit` failure is a `protocol_error` unless `resets_at > ts`.
- **R4-5.** If `resumed_from` names an unknown run, return an error. Fail closed.
- **R4-6.** Failure options are emitted in contract order, with labels taken from the contract and never invented.

**3g (test author, change only `acceptance/`).** Replace the substring helper at `review0007_test.go:259` with a reader of the structured member. Pin R4-2…R4-6 with boundary and negative cases. Update README and REPORT. Commit and push.

**3h (implementer, do not edit `acceptance/`).**
- Make the contract change in `gate.v1` and regenerate.
- Implement all of the decisions above. Fix the nits R4-7 and R4-8 if trivial.
- Add fix-log rows to `plan/f3-03f-fix-log.md`.
- Run `go clean -testcache`, then `make check` three times in a row. Commit and push.

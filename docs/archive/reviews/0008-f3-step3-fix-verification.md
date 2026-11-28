> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/exotic-failures.md.

<!-- Verification of Ф3 step 3 fixes (3e/3f) by Claude Opus 5.5 (high), 27.11, at 1dd44e3; Codex weekly quota nearly exhausted. -->

Verification of the Ф3 step 3 fixes (review 0007 → 3e/3f), read-only at origin/f3-step3 = 1dd44e3. Static review only: the sandbox would not let me run go, so the evidence is code reading. The make check result (3 of 3 passes) is taken from the brief.

1. STATUS PER R3-n
- R3-1 fixed (apply.go:397). R3-2 fixed (apply.go:474, knownRunLeaseID). R3-3 fixed per rule 3 (ended.go:727 isLeaseLost; client_release settles the view only, expiry/revoke/unknown/draining without own release stop the run).
- R3-4 fixed (ended.go:137 checks schema = output_contract, edge exists, body.status = routing_key, gate context). R3-5 fixed (ended.go:77). R3-6 fixed (apply.go:423); pinning is covered under R4 below. R3-7 fixed (cancelTask apply.go:669; done ended.go:250).
- R3-8 fixed. cloneHostresLease/cloneHostresUsage cover all 7 counters of the pinned hostres UsageSummary, plus WaitedMs and WaitMsByReason. I walked every pointer, slice and map field in State, Derived and Command and found no remaining alias.
- R3-9 fixed in behaviour (apply.go:292-302), but see R4-1. R3-10 fixed for the listed bounds (ended.go:313, rune counts), see R4-2. R3-11 fixed (graph.go gateEdgeHasContext; generated contract/gate_kinds_gen.go, and check.sh regenerates and diffs it).
- R3-12 fixed (validate.go covers every nested enum the README lists, plus invocation kind, route source, answer actor, delivery_rejection). R3-13 fixed: the ES6 Number::toString branches are correct (1e21 → 1e+21, 1e-7, 0.000001, 123.456, -0 → 0). R3-14 fixed (apply.go:754 addSecondsChecked; no other time.Duration arithmetic is left in core). R3-15 fixed (oracle_test.go:585 derives the expected view, generation and stop). R3-16 fixed (decode.go selectFirstLeaf, deterministic (ptr, kw) minimum).

2. NEW FINDINGS
- R4-1 MAJOR, internal/contractgen/main.go:1007. NeedsExtendBudgetS is derived from prose with strings.Contains(note, "extend_budget_s"). That makes the gate.answered accept/schema_invalid decision depend on free text, which breaks the "no decision from free text / spec is data" rule. The default sentinel `<...>` at :984 is the same kind of heuristic. The acceptance helper extendOptions (review0007_test.go:259) uses the same substring, so test and implementation agree by construction. Counterexample: change the note to "never needs extend_budget_s" or "needs an amount", run make contracts, and the pairing silently flips while check.sh still passes. Fix: add a structured member to x-faro-gate-kinds, e.g. failure.options.extend_budget.requires: ["extend_budget_s"], plus an explicit agent_default:true. Generate from that, fail closed on unknown members, and have a separate acceptance run read the same member.
- R4-2 minor, ended.go:345. Agent option ids are length-checked only. common.v1 key says no whitespace or control characters (byte loop), and no code enforces that anywhere, so id "go ahead" produces a gate whose option id breaks the key contract. Fix: add a byte-loop key check here and route failures to invalid_output.
- R4-3 minor, ended.go:354. An agent option with id "cancel" is silently replaced by the fixed cancel option, losing the agent's label and meaning. Fix: treat a reserved id as invalid_output.
- R4-4 minor, ended.go:77/565. A limit failure whose resets_at is at or before ts retries at once. limit is exempt from the breaker, so stale resets can loop on an exhausted account. Fix: treat resets_at ≤ ts like a missing reset (protocol_error), or require resets_at > ts.
- R4-5 minor, apply.go:426. If resumed_from names an unknown run, requiredRetryRoute returns nil, so no route is pinned (fails open). Fix: return an error.
- R4-6 nit, main.go:989/1047. Failure options are emitted sorted (cancel, extend_budget, retry) with labels invented from ids; the contract example and README list cancel, retry, extend_budget.
- R4-7 nit, ended.go:29. Input enums in stage_run.ended are checked after the task/run rejections (lease_observed checks them first), which is inconsistent.
- R4-8 nit, canonical.go:118. JCS folds integers above 2^53 (version 9007199254740993 hashes the same as …992). That is RFC-conformant, but FR-12 says "any value change changes it". Cap integers in the declarations at 2^53.
- Route pinning (asked): pinned are limit retries and session-loss resumes (through resumed_from) and transient retries (predecessor's class, no gate). Not pinned: the fresh session after resume_attempts, a retry after a resolved gate, the next stage, and deliver runs (null route). No legitimate fresh-session retry is wrongly rejected.

3. TEST QUALITY (3e)
Wrong implementations that would still pass:
- one that over-pins routes: no test admits a changed route on a fresh-session or gate-resumed retry;
- one that does unchecked arithmetic on the decision-gate deadline: TestRule1TimestampArithmeticFailsClosed covers only the failure gate and transient retries;
- one that counts bytes instead of runes for labels: all boundary cases are ASCII, while Dima writes Cyrillic;
- one that hand-writes a table under a "// Code generated" header: the rule-5 test only checks the header, though check.sh's regenerate-and-diff covers this;
- the extend_budget pairing, whose test is tautological (R4-1).
Everything else is pinned well: the oracle derives the settle result, checks aliasing after return, requires exactly task.Output{} on error, and tests JCS with known answers.

4. invalid_output failure_signature = nil
It is contract-valid: stage-run.v1 has failure_signature anyOf [sha256, null] with no iff, and gate.v1 context.failure_signature is optional. It is also semantically right: the signature hashes the worker's typed failure details, and here the worker reported a success, so core should not invent one. The breaker is not affected because invalid_output always opens a gate at once. Recommend saying "null when core reclassified a success" in event/stage-run descriptions. Inconsistency to note: limit→protocol_error keeps the worker's limit signature.

VERDICT: fix step needed. R4-1 is the only major; it is small but needs a contract member plus an acceptance amendment from a separate run. If the orchestrator rules the note is an accepted token, downgrade it to minor, and the verdict becomes accept.

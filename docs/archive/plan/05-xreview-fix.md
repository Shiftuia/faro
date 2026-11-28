> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 05: apply the cross-model review (design fix, no Go code)

**Inputs:**
- `docs/reviews/0002-cross-model-review.md` (Codex gpt-6.2-astra; it reviewed faro and hostres together);
- the fixed hostres package: `~/dev/hostres` after its step 05 (commits 2aa67d5 and 1455c85). Read its ADR §7 (confirm fence), `docs/client-integration.md` §1 ("what faro must change"), `contracts/README.md` (the pin set and the unknown-value rules), and `plan/05-fix-log.md`.

## Decisions (binding)
1. **Apply every faro finding: X-1, X-2, X-3, X-5 (client side), X-7…X-10, X-13…X-20.** Each one is applied, or rejected with a reason in `plan/05-fix-log.md`.
   - **X-19:** `invocations` is the only source of agent usage. Run and task totals are derived from it.
   - **X-20:** Ф3 is 8 runs, re-ordered as the review proposes. Ф2 hostres plus its Go client are a prerequisite for the worker step.
2. **Align with hostres 05 exactly:**
   - there are no nested or child leases: a stage declares its whole CPU, memory and GPU need up front;
   - every payload runs under `hostres exec` (confirm fence, exit 77 = denied, check `confirmed_at`);
   - cancel by request = replay the stored request, then release;
   - outbound requests are validated against the pinned hostres request schemas, and inbound responses against an explicit projection;
   - broker events are keyed by broker id plus event UUID, and the cursor is committed together with ingestion.

   Update the validator so it checks both directions against the real hostres fixtures (X-10).
3. **Recovery contracts are the point of this step.** For every side effect, the ADR names:
   - the durable intent recorded before it (unit start, vault push, integrate push, deploy, self-deploy);
   - the probe after an ambiguous outcome;
   - the single resulting event.

   Put the three release-gate outcomes from the review's verdict into `docs/acceptance-scenarios.md` as step-by-step scenarios:
   - an uncertain start resolves to exactly one execution or an explicit gate;
   - a cancel while queued leaves no runnable work;
   - an acknowledged vault push is recovered with its original SHA.

   Add scenarios for X-3 (lease lost and watchdog expiry) and X-8 (deploy retry or a newer deploy).
4. Same rules as step 04:
   - no regex or `pattern`;
   - UUIDv7 ids plus integer seq;
   - no yield or borrow;
   - keep it small, and prefer deleting machinery over adding it.

   The ADRs stay within their current size (±15 %).

## Acceptance
- **AC-1:** fix-log rows for every faro finding listed in decision 1.
- **AC-2:** the validator passes, including the new two-way hostres pin check against `~/dev/hostres` fixtures. There are zero `pattern` keywords, and all migrations load in order. Show the output.
- **AC-3:** `docs/acceptance-scenarios.md` covers the 3 gate outcomes plus X-3 and X-8.
- **AC-4:** `docs/phase-3-slice.md` is updated (8 runs, prerequisites explicit). `plan/05-report.md` gives before/after counts.
- **AC-5:** everything is committed and pushed, there is no Go code, and nothing outside the repo was changed.

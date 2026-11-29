> Historical, not authoritative. Step-6 cross-family test gate by Claude Sonnet, 28.11.

Verdict: FIX STEP NEEDED. Static review only: go commands needed approval, so no test was run. Nothing changed, committed or pushed (brief is read-only). Full text with simplest fixes is in the message before this result.
Ranked 1-3 (critical): stage_run.ended is never submitted; no intake-created task is ever scheduled (current_stage is NULL); derived events and IDs are unchecked. Fix all three with an end-to-end flow.
4 (high): Run need not wake on a commit. Fix: synctest submit with no time advance.
5 (high): probe passes read-before-BEGIN IMMEDIATE and split writes. Fix: authorizer lock check, plus HTTP cancel rollback trigger.
6-8 (high): replay identity mutates only reason/cancel target; per-endpoint permissions unpinned; engine.Startup need not call CheckStartup.
9-12 (medium): no cancel or same-key race rows; duplicate/mismatched/ok:false command results; intake rules and gate paths; dispatch payload unchecked.
Q2: no SPEC/INVARIANTS contradiction or excess mechanism found; note no startup maintenance seeding and raw-request submit hash.
Q4: real transactions, but interleaving is forced only at the implementation-placed afterRead hook.
Q5: stub API is the simplest fit; the fixes need no new API.
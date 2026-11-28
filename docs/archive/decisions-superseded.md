> Historical, not authoritative. Current: docs/decisions.md.

# Superseded decisions

Decisions moved out of `docs/decisions.md` because later decisions wholly superseded them. Preserved verbatim for provenance.

### D-076 Re-pin hostres to `e575bf7` in Ф3 step 1
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: step 1 re-pins hostres from `a7876d2` to `e575bf7` (`format: uuidv7` on broker ids, integer `maximum`s, required `ttl_s`).
- Why: hostres contracts changed after faro's design pin.
- Source: [plan/f3-01a-acceptance.md](../plan/f3-01a-acceptance.md); morning note 27.11; be2ce06
- Status: superseded by D-078, D-081

### D-064 Ф3 is 13 one-run steps
- Date: 2026-11-26 · Decided by: orchestrator (default, Q16)
- Decision: 13 steps of one run each; hostres Ф2 step 1 is a hard prerequisite.
- Why: review 0003 measured a 1.5–2.5× overrun of the 8-run plan (G-17).
- Source: [plan/06-fix-log.md](../plan/06-fix-log.md); 982e40b
- Status: superseded by D-074

### D-051 Ф3 in 8 runs, reordered
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: Ф3 is 8 runs in the review's order; hostres Ф2 and its Go client precede the worker step.
- Why: review 0002 X-20.
- Source: [plan/05-xreview-fix.md](../plan/05-xreview-fix.md)
- Status: superseded by D-064

### D-041 Future-phase schemas in `contracts/next/`
- Date: 2026-11-26 · Decided by: orchestrator (review 0001 F-32 default)
- Decision: Ф4–Ф6 schemas live in `contracts/next/` with a phase patch file; migrations split by phase.
- Why: keep Ф3 code free of later values.
- Source: [plan/04-fix-log.md](../plan/04-fix-log.md) F-32; f0963dd
- Status: superseded by D-057

### D-002 All shuffler work on Opus 5.5
- Date: 2026-11-26 · Decided by: Dima
- Decision: all shuffler work runs on Opus 5.5; on a quota limit, wait for the reset rather than change model.
- Why: not recorded.
- Source: plan of record log 26.11 and §10
- Status: superseded by D-055

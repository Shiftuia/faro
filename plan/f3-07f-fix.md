# Step 7f: fix round for review 0032 (round 2 of 2 of the D-132 design)

Review: `docs/archive/reviews/0032-f3-07e-verify.md`.

## Decisions (Dima / orchestrator, 2026-11-29)
- **Finding 1 (edited migration 0001).** Faro has no deployed database yet. Until the Ф5 cut-over, only fresh databases are supported, and `0001_init.sql` may be edited.
  - Record this as one line in `docs/decisions.md`: migrations freeze at the first real deployment (Ф5), and after that every schema change is a new numbered migration.
  - Make startup fail closed if the DB's schema does not match the embedded one, so an old dev DB never runs against new code. Compare a schema fingerprint stored at creation; do not use regex. No upgrade code.
- **Finding 2 (abandoned credentials still sent).** Bind outbound hostres request admission to a per-history cancellable context. A reset cancels it before its transaction commits, or atomically with the commit, so a command paused after credential acquisition never sends.
- **Finding 3 / X-24 (restored run stuck below the saved revision).** The watcher compares the broker instance against the instance stored with the lease projection, not against the latest recorded instance. On a mismatch, the D-132 loss path runs.
- **Coverage.** Restore tests at the reset boundary, against the new loss rule:
  - a stale reset signal;
  - a late lease reply or SSE reply at the writer boundary after a reset;
  - a contradictory lease owner or request id triggers the loss path.

## Part 1: acceptance tests (Codex)
Write tests for each item above, plus a command paused between credential acquisition and send.

## Part 2: code (Sonnet)
Make Part 1 green without editing `acceptance/`.

Rules: no regex. Never run other agent CLIs. `GOFLAGS=-count=1 TMPDIR=/home/shiftuia/.hermes/cache/scratch make check` must be green.

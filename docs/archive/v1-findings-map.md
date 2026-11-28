> Historical, not authoritative. Current: docs/SPEC.md §8 and docs/ARCHITECTURE.md §9.

# v1 findings → faro

Status: proposed (step 01; references updated in steps 04 and 06, every row still mapped; rows that point at FR-4–FR-8, FR-24, FR-32–FR-35 and FR-49–FR-64 are now delivered by Ф4 or later). Every finding about v1 (`~/dev/shuffler` at `0efaa33`) maps either to what prevents it in faro, or to `dropped` with a reason.

Sources:
- B1–B19 and R1–R14: architecture review, plus their status in the current-state note §5.
- N1–N13: current-state note §6.
- 1–18: chat issues file (`2026-11-26-shuffler-issues-from-chat.md`).
- E1–E25: board audit `E-board.md` (board risks in §0/§2, incidents in §6).

FR/NFR numbers refer to [PROJECT_SPEC](PROJECT_SPEC.md). A1 means [ADR-0001](adr/0001-faro-architecture.md), A2 means [ADR-0002](adr/0002-task-store.md), A4 means [ADR-0004](adr/0004-agent-runs.md), and WT means [work-types.md](work-types.md).

## Bugs B1–B19
| id | finding | prevented by |
|---|---|---|
| B1 | result fields overwritten by later indented keys | FR-29 (schema JSON result, no text result file); faro never writes into agent output (A1 §3) |
| B2 | block kind from prose; "usage limit" → requeue | A2 §4: typed gate kinds, a question needs `blocked` + options in `result.*.v1`; NFR-1 |
| B3 | acceptance "met" vetoed by evidence regex | FR-57: `review.v1` answers each `AC-n` with evidence; the reviewer judges, no regex veto |
| B4 | `total_cost_usd: 1.429` read as a limit | FR-30: classification only from the terminal event's typed error fields |
| B5 | Playwright/Vitest ids never map to diff paths | FR-50, FR-54: JUnit `file` normalised repo-relative; an unattributable red goes to the agent |
| B6 | video-studio steps escape the CPU scope | FR-40: the whole process tree runs in the hostres lease slice; repo scripts must use `$HOSTRES_SLICE`; hostres reports unleased users |
| B7 | push failure classified from last 6 output lines | FR-59: `git push --porcelain` status lines only |
| B8 | backfill starts not persisted | dropped: no EASY backfill (hostres uses safe first-fit, and every grant is a hostres event) |
| B9 | accounts DB error = no cooldowns | NFR-4 (fail closed); FR-32 (unknown quota = ineligible for every model the pool applies to) |
| B10 | card steps silently skipped on OSError | FR-49 + NFR-4: a step error is a typed `infra` result, never a skip |
| B11 | systemctl failure prunes a live marker | A1 §5: liveness from unit state + (pid, start time, boot id); a query error keeps the run and alerts; `lost` only when the run dir has no terminal event and no exit.json (A4 §1) |
| B12 | `git fetch` without timeout | NFR-15: every subprocess has a timeout (`gitx`, `sysexec`) |
| B13 | `holds_permit` trusts stale ticket JSON | the repo lease is two `stage_runs` columns under a partial unique index, fenced by a writer seq (FR-25); host leases belong to a heartbeated hostres session and are fenced by lease seq (FR-45, A1 §9); NFR-13 |
| B14 | cooldown cleared from stale usage data | FR-33: cleared only by provider reset or a snapshot collected after the cooldown |
| B15 | docker grant forgeable through env | FR-62: deploy is a faro stage driven by a typed grant; agents get no docker or deploy access, enforced by tool allowlists, `InaccessiblePaths=/run/docker.sock` and a refusing docker shim (WT §1.3, A4 §7) |
| B16 | `steer:` from any author | FR-7: steer only from `dima`/`randy`, typed comment kind |
| B17 | `waiting_on=limit` matched "author"; head-of-line from prose | FR-26: typed wait reasons computed live; NFR-1 |
| B18 | test ran git in the real hq repo; skipif | NFR-8: hermetic tests, fake git remote; FR-55 enforces no-skip for repos. (Fixed in v1 too.) |
| B19 | import cycle | A1 §1 import table enforced by `go-arch-lint`; Go forbids import cycles |

## Review findings R1–R14
| id | finding | prevented by |
|---|---|---|
| R1 | LLM outputs are free-text contracts | FR-29, FR-57; A1 §6 structured output |
| R2 | block kind / requeue cause from prose | A2 §3–§4 typed transitions and gates; NFR-1 |
| R3 | limit detection over whole events | FR-30; A1 §6 classification table |
| R4 | admission does not own video-studio CPU | FR-40; hostres (decision log 3) |
| R5 | 80 h/day token waits; backfill unmeasured | FR-43 (`cpu.weight` burst), FR-48 (measured p90); backfill dropped |
| R6 | fail-open decision inputs | NFR-4 |
| R7 | substring red classification; push from text tail | FR-50, FR-54, FR-59 |
| R8 | own facts read back from prose | NFR-1, NFR-5; typed event payloads (A1 §4) |
| R9 | time-window attribution | NFR-5: joins by event id, SHA, boot id, pool id |
| R10 | duplicate stores, catch-all `state` | NFR-3: one relational schema, one writer per fact, no KV table; waits are computed (FR-26) |
| R11 | one rule, several owners | A1 §1 one owner per concern (`gitx`, `core/route`, `contract`); FR-75 config defaults in one place |
| R12 | growth against plan; ADR as changelog | NFR-10 size budget + kill metric per feature; one ADR per decision |
| R13 | flaky, host-dependent tests | NFR-8 |
| R14 | prose commit waiver; env docker grant; unauthenticated steer | `commit_policy` field (A2 §2), FR-62, FR-7 |

## New defects N1–N13
| id | finding | prevented by |
|---|---|---|
| N1 | agy-gemini lane silently ineligible (pool label drift) | FR-32: pools matched by id, with `applies_to` model families (Gemini Pro vs the rest); a missing pool id raises an alert (FR-81); `/v1/routing` shows why each model is ineligible (FR-94) |
| N2 | `shuffler gc` never scheduled | FR-83: GC is scheduled inside faro and recorded as events |
| N3 | `cleanup_kept_tmp` deletes any dir a test prints | NFR-14: deletes only inside faro-owned roots, never from tool output |
| N4 | markers written non-atomically, pruned when unreadable | no marker files: run state is DB rows (A1 §3); NFR-13 for shared files |
| N5 | landed marker lifecycle, no operator verb | FR-61: `landed` is a typed integration record; gates give the operator options (A2 §4) |
| N6 | repo-specific rule (`VIDEO_TEST_KEEP_TMP`) in shuffler code | NFR-16: per-repo env comes from the repo contract |
| N7 | PID-keyed wait files leak; scope files and locks never pruned | no PID-keyed files; FR-83 GC covers all faro roots |
| N8 | `suite_runs.repo` unreliable; `stage_events.repo` NULL | A2 §2: `repo_id` from a registry, foreign keys (NFR-3) |
| N9 | timeline shows `queued` for un-assigned cards | the timeline is computed from the one event log (FR-71); no external board to drift |
| N10 | log lines without timestamps; noisy `recovered` rows; 3.7 MB export rewritten every minute | FR-90 (JSON logs with ts and ids), NFR-12; health is computed, not appended; an API read by seq instead of a rewritten file (FR-74) |
| N11 | orphan temp files in export dir | FR-83 GC sweeps faro temp files; no export files (FR-74) |
| N12 | dead tables and duplicated columns | NFR-3: goose migrations; tables only with a named owner |
| N13 | temporary `cpu_tokens=12` with no expiry | FR-84: switches carry `expires_at` and notify on expiry |

## Chat issues 1–18
| # | issue | prevented by |
|---|---|---|
| 1 | landed card re-dispatched after deploy | FR-61; WT §1.5 (loader rejects edges back to agent stages); runtime guard in core/task and the already-on-main check in integrate (F-7, FR-59) |
| 2 | red-tree guard + unparsed red = stuck card | FR-51, FR-52 (audited `allow-rerun`), FR-50 (JUnit) |
| 3 | no hold for a running card | FR-77; A2 §3 `held` |
| 4 | per-card TMPDIR breakage | faro-owned `TMPDIR` per run on a short on-disk root, inode fallback, `chmod -R u+w` before GC (A4 §6); per-repo temp root from the repo contract (NFR-16); GC (FR-83) |
| 5 | manual complete keeps the wake subscription | dropped: there are no subscriptions; notify reacts to events (FR-68) |
| 6 | flakes (shuffler, HQ, Studio) | faro's own tests: NFR-8. Other repos' flakes: dropped as faro scope (repo work); faro keeps no-retry plus the signature breaker (FR-39) and no-skip (FR-55) |
| 7 | Studio suite > 3 × `expected_seconds` | FR-56: declared `timeout_s` per step; `overrun` opens a gate instead of livelocking |
| 8 | Studio tests escape admission | FR-40 |
| 9 | S wall cap counts e2e time | FR-38 |
| 10 | host crash lost sessions | FR-36 (session id assigned before launch); agents survive a faro restart and are collected from the run dir (A4 §1); checkpoint refs (A4 §Later, Ф4); `lost` → resume (A1 §6) |
| 11 | spend accounting | FR-72 (per invocation, partial when no terminal event), FR-73, FR-98 |
| 12 | priority inversion / 10-of-8 running | FR-22, FR-23, FR-27: one deterministic scheduler and one slot counter |
| 13 | bottleneck card owning a shared fix | dropped: planning practice, not executor behaviour; typed deps (FR-4) make the wait visible |
| 14 | same-tree red stored twice | FR-51: one table; NFR-3 |
| 15 | retry checks same tree while main moved | FR-53 |
| 16 | red "outside the diff" from assertion text | FR-54: JUnit attribution, otherwise the agent decides with a typed answer |
| 17 | integration repair leaves MERGE_HEAD | FR-60: merge aborted, clean workspace, typed conflict input |
| 18 | stale admission-wait text | FR-26 (live typed reasons); hostres FR-42 |

## Board audit E1–E25
| id | finding (`E-board.md`) | prevented by |
|---|---|---|
| E1 | 19 open cards without front-matter or `## Do` | FR-1 (schema at intake); FR-85 (imported as `needs_rewrite` drafts) |
| E2 | 6 cards carry prose `docker-allow:` grants | A2 §2 typed `grants`; FR-62 |
| E3 | 32 `ready` cards unassigned, ideas mixed with work | FR-8 `draft` never scheduled (Ф4); ideas live in the vault (A2 §1) |
| E4 | missing chain links (Grandma June, Warpgate, test.sh editors) | dropped as a planning gap; FR-4 typed deps and FR-85 import of links are the tools |
| E5 | duplicate cards (t_94244731≈t_ae830e66, t_728bbaef≈t_23d05bfd, …) | dropped: planning hygiene. FR-3 only stops machine duplicates |
| E6 | contradicting requirements (feature freeze vs t_40cf3c34 and others) | dropped: process; resolved by plan §7 |
| E7 | four cards edit `scripts/test.sh` without a link | FR-24 (`exclusive`), FR-4 deps; serialisation stays a planning decision |
| E8 | stale Opus pins on cards | FR-35 + A2 §2: pins validated against config at intake and import |
| E9 | stale steering comments contradict re-parenting | FR-7: steer is typed and delivered once; brief edits are `task.edited` events |
| E10 | Codex state ambiguous (config vs HQ switch vs skill) | FR-84: one switches table; effective routing state shown by `/v1/routing` |
| E11 | t_e7e036f3 Fable L tier reverted | routing is config data (FR-31); a revert is a config change, no code |
| E12 | t_c386b469 suite capacity raised, then reverted (timing reds) | capacity is a hostres switch with actor and reason (FR-84, FR-45); dropped as a code defect |
| E13 | t_e0e79c10 worktree guard broke deploys and multi-repo | deploy is a faro stage (FR-62); multi-repo is a declared workspace kind (WT `worktree-set`) |
| E14 | t_346ffa07 live-checkout detector false positives | agents never write live checkouts: read-only unit paths (A4 §7) and a post-run HEAD/status compare (FR-58); NFR-5 (no time-window attribution) |
| E15 | t_7e14adf1 TMPDIR move broke ~13 Studio cards | NFR-16: temp root from the repo contract; faro-owned run temp dir (A4 §6) |
| E16 | t_d3b427ba / t_72e2cbb9 lane choices reversed | dropped: routing decisions, not defects; routing as data (FR-31) |
| E17 | t_357c2799 / t_890b8bce stuck same-tree reds, manual DB edit | FR-51–FR-53 |
| E18 | t_a63587cb introduced its own flaky test | NFR-8 |
| E19 | t_dbf95fdb and two others re-dispatched after landing | FR-61; F-7 runtime guard and already-on-main check (FR-59) |
| E20 | t_65b233a4 admission blind to Studio | FR-40 |
| E21 | t_66c9f3d5 backfill unmeasurable | dropped: no backfill |
| E22 | t_730616c5 preempt, 0 uses | dropped: no preempt (decision log 5) |
| E23 | board report cron never reached Dima | FR-68: each notification delivery and its result is an event; failures alert (FR-81) |
| E24 | t_6155c6f1 one bad model pin crashed the whole tick | FR-35 (pins validated at intake); `Apply` errors are per event (A1 §2) |
| E25 | t_9a4183ef agy hung after its final result for 24 h | FR-37: kill after `exit_grace_s` past the terminal event |

# Documentation cleanup inventory

I inventoried **77 tracked files** on Faro `f3-hardening` at `e81332a` and **90 tracked files** on hostres `f2-step4` at `6160513`. I used the committed branch contents for implementation status. Hostres also had in-progress test and check-script changes in the working tree. This was a read-only inspection. I made no changes and did not run the test suites.

In the inventories, **current truth** means the file contains material that should be carried into the new documents. An accepted requirement can still be pending implementation. **History** includes evidence and instructions for completed runs. Decision IDs are repo-local. A later amendment supersedes only the clauses it changes.

## Faro

### 1. File inventory

**`docs/` and `docs/adr/`**

| File | Verdict |
|---|---|
| `docs/PROJECT_SPEC.md` | Current truth for Ф3 requirements. Carry forward the current FR/NFR numbers. Archive future-phase designs and reconcile the exceptions below. |
| `docs/acceptance-scenarios.md` | Current truth for recovery outcomes, including G-1i, G-2g, R-9 and R-11. Carry the required outcomes and retain the full scenarios as historical evidence. |
| `docs/db.md` | Current truth for table and column ownership, JSON projections and transition constraints. Check each migrated claim against the DDL and queries. |
| `docs/decisions.md` | Current truth as a ledger. Some status lines predate branch implementation and some entries contain replaced clauses. |
| `docs/exotic-failures.md` | Current truth for residual risks and their dispositions under D-107. Preserve the still-relevant failure behavior before archiving the register. |
| `docs/open-questions.md` | Partly superseded. D-107–D-123 settle or refine several older defaults. D-123 supersedes the run-directory location for the unresolved hostres submit intent. |
| `docs/phase-3-slice.md` | Partly superseded. The vocabulary, step gates and exit criteria remain relevant. D-081 supersedes its vendored pin. The step order and estimates are planning history. |
| `docs/status.md` | Partly superseded by `e0966da`, `05200fc`, `343790b` and `e81332a`. Its later-step ownership and hostres gates remain useful. Update the implementation record at merge. |
| `docs/v1-findings-map.md` | History. Preserve the rationale behind current safeguards. Many mappings describe Ф4–Ф6 or earlier requirement wording. |
| `docs/work-types.md` | Current truth for `research`, its aliases, workspaces and permissions. D-117 makes the schema the source of profile values. D-119 adds delivery preflight details. |
| `docs/adr/0001-faro-architecture.md` | Partly superseded by D-081 and D-114–D-123. Retain the component model, lifecycle, ladder, recovery and rationale with the corrections below. |
| `docs/adr/0002-task-store.md` | Current truth for task state, gates and API semantics as amended by D-121. The approved H1c detail governs startup integrity and live waits. |
| `docs/adr/0003-contracts-and-codegen.md` | Partly superseded by D-078/D-081, ADR-0005 and H2. The present-phase layout, two profiles, tagged payloads and vendoring remain active. |
| `docs/adr/0004-agent-runs.md` | Current truth for the accepted worker design. Collector precedence and FR-58 attribution still have explicit later-step owners. |
| `docs/adr/0005-codegen.md` | Current truth for the implemented model/decoder split, strict decoding, codegen and pin. Use the H2c behavior for regeneration comparisons. |
| `docs/adr/0006-f3-hardening-and-ownership.md` | Current truth for H1c and the H2 acceptance boundary. Its step assignments distinguish landed primitives from future runtime wiring. |

Sources: [PROJECT_SPEC](faro-wt/hardening/docs/PROJECT_SPEC.md), [status](faro-wt/hardening/docs/status.md), [ADRs](faro-wt/hardening/docs/adr), [H2 completion spec](faro-wt/hardening/specs/0003-h2-hardening.md).

**`docs/reviews/`**

| File | Verdict |
|---|---|
| `0001-design-review.md` | History. Initial blockers and alternatives, with dispositions in step 04. |
| `0002-cross-model-review.md` | History. Cross-repo contract and recovery evidence, with dispositions in step 05. |
| `0003-gemini-review.md` | History. Scope-cut rationale and measured run-size estimates. |
| `0004-step06-diff-verification.md` | History. V-series recovery corrections landed in the next design pass. |
| `0005-f3-step1-code-review.md` | History. Decoder, codegen, lint and pin findings. |
| `0006-f3-step1-fix-verification.md` | History. Remaining step-1 boundary failures, addressed by 1f. |
| `0007-f3-step3-code-review.md` | History. Initial pure-core and oracle gaps, addressed by 3e–3h and follow-ups. |
| `0008-f3-step3-fix-verification.md` | History. Typed-result and transition follow-ups. |
| `0009-f3-step3h-verification.md` | History. Acceptance verdict with carry-overs taken into H2. |
| `0010-f3-step3-postmerge-review.md` | History. Core result, metadata and persistence findings taken into 3i. |
| `0011-f3-step3-postmerge-review-sol.md` | History. Companion 3i findings and regression evidence. |
| `0012-f3-step3i-review.md` | History. Schema-to-SQL, metadata and gate-default evidence for 3j and H2. |
| `0013-f3-step3j-verify-sol.md` | History. Signed zero, delivery-ref bounds and retry-order evidence for 3k. |
| `0014-f3-step3k-verify-sol.md` | History. Constraint parity and the X-12–X-14 dispositions. |
| `0015-f3-step3l-verify-sol.md` | History. Accepted carry-overs subsequently addressed by H2. Preserve the non-shipped graph case as X-15. |
| `0016-f3-h1-design-review.md` | History. The lost-reply and replay findings survive. The proposed terminal bit and typed observation provenance were superseded by D-123. |

Sources: [reviews](faro-wt/hardening/docs/reviews), [exotic failures](faro-wt/hardening/docs/exotic-failures.md).

**`plan/`**

| File | Verdict |
|---|---|
| `01-design-baseline.md` | History. Initial design scope and acceptance brief. |
| `01-report.md` | History. Baseline decisions, rejected options and v1 observations. |
| `02-contracts.md` | History. Initial contract and DDL brief with accepted defaults. |
| `02-report.md` | History. Original schema/DDL evidence and unresolved baseline gaps. |
| `03-review.md` | History. Independent review brief. |
| `03-report.md` | History. Review handoff. |
| `04-fix.md` | Partly superseded by D-057/D-059/D-060 on future schemas and scope, and by D-049/D-081 on hostres alignment. |
| `04-fix-log.md` | History. Finding-to-fix trace for review 0001. |
| `04-report.md` | History. Step-04 counts and verification of the then-current phase overlays. |
| `05-xreview-fix.md` | Partly superseded by D-057/D-074/D-123 on overlays, run order and submit recovery. |
| `05-fix-log.md` | History. Review 0002 dispositions. |
| `05-report.md` | History. Recovery rationale, the old eight-run plan and before/after counts. |
| `06-cut-and-fix.md` | Partly superseded by D-074 on execution order. D-057/D-059/D-060 retain the scope cuts. |
| `06-fix-log.md` | History. Scope cuts and review 0003 dispositions. |
| `06-report.md` | History. Measured reductions and omitted scope. |
| `07-close-v.md` | Partly superseded by D-081/D-120/D-123 on the pin and recovery details. Keep V-series outcomes. |
| `07-fix-log.md` | History. Verification 0004 dispositions. |
| `07-report.md` | History. Step-07 verification and sizing evidence. |
| `docs-decisions.md` | History. Brief that created the ledger and status page. |
| `f3-01a-acceptance.md` | Partly superseded by the 1a-2/1c/1e amendments and D-075/D-078/D-081. |
| `f3-01a2-repin-leaf.md` | Partly superseded by D-081 on the pin. D-078 retains the leaf boundary. |
| `f3-01b-implement.md` | Partly superseded by ADR-0005 and D-081–D-088 on implementation details. |
| `f3-01c-acceptance-amend.md` | History. Review 0005 acceptance amendments and the 3k pin update. |
| `f3-01d-fix.md` | History. Review 0005 implementation brief. |
| `f3-01d-fix-log.md` | History. Verification evidence for 1d and 1f. |
| `f3-01e-acceptance-amend.md` | History. Verification 0006 acceptance amendment. |
| `f3-01f-fix.md` | History. Final step-1 implementation brief. |
| `f3-03a-acceptance.md` | Partly superseded by 3e–3l and H2, especially the oracle and storage boundaries. |
| `f3-03b-implement.md` | History. Initial core implementation assignment. |
| `f3-03d-lint.md` | History. Re-enabled QF1001 under D-090. |
| `f3-03e-acceptance-amend.md` | History. Step-3 review-derived acceptance requirements. |
| `f3-03f-fix.md` | History. Review 0007 implementation principles. |
| `f3-03f-fix-log.md` | History. 3f and 3h closure evidence. |
| `f3-03g-amend-and-fix.md` | History. Verification 0008 follow-up. |
| `f3-03i-amend-and-fix.md` | Partly superseded by D-109/D-110 on metadata retention and oversized delivery refs. |
| `f3-03i-fix-log.md` | History. Review 0010–0014 evidence and regression mapping. |
| `f3-03j-fix.md` | History. Per-component metadata, text and gate-default work. |
| `f3-03k-fix.md` | History. Generic validator, attempt and ref rules recorded in D-110. |
| `f3-03l-fix.md` | Partly superseded by H2 on generated membership/uniqueness rules and full-schema bounds. |
| `f3-h1-ownership-design.md` | Partly superseded by D-120/D-121/D-123. Keep scheduling ownership and the verified SQL counterexamples. |
| `f3-h1b-design-fix.md` | Partly superseded by D-123. Keep cross-endpoint replay, live-wait matching and D-Bus job reconciliation. |
| `f3-h1c.md` | History. Final design brief, reflected in D-123 and ADR-0006. |
| `f3-h2-implement.md` | History. H2 build/test brief. Later test-author commits amended step-1/3 oracles. |
| `trap-hunt.md` | History. Candidate hazards from an older tree, with several claims qualified by verification. |
| `trap-hunt-verify.md` | History. Reproductions and narrower recommendations adjudicated by ADR-0006. |

Sources: [plan files](faro-wt/hardening/plan), [trap-hunt verification](faro-wt/hardening/plan/trap-hunt-verify.md), [ADR-0006](faro-wt/hardening/docs/adr/0006-f3-hardening-and-ownership.md).

### 2. Decision inventory

“Active, later phase” preserves an accepted direction without promoting it into the current specification. “Implicitly contradicted” identifies an older clause that still reads as current in its entry.

| ID | Status and disposition |
|---|---|
| D-001 | Active. Fabro supplied ideas only. |
| D-002 | Superseded by D-055. |
| D-003 | Active for direct v2 migration. The clause about v1 taking work while v2 is built is implicitly contradicted by D-016. |
| D-004 | Active. Faro owns its store. Hermes archive/import is later-phase work. |
| D-005 | Active for mandatory hostres on the supported Linux path. D-089 qualifies future macOS workers. |
| D-006 | Active. No preempt or yield. |
| D-007 | Active. v1 stays read-only. |
| D-008 | Active. Ordered routing, with full multi-account routing in Ф4. |
| D-009 | Active. Role ceiling intersects stage permissions. |
| D-010 | Active, Ф6. Any available machine may be a worker, subject to D-089. |
| D-011 | Active. Faro and hostres are separate named repos. |
| D-012 | Active for structured outcomes, spec-lite and separate acceptance. Claude-only execution is implicitly contradicted by D-055/D-112 and subsequent briefs. |
| D-013 | Active. Transactional outbox, one writer and pure core. |
| D-014 | Active. Go, SQLite WAL, sqlc, goose and enforced boundaries. |
| D-015 | Active. Separate task/run states, typed waits/gates and one ladder. |
| D-016 | Active. Park v1 and other work until migration. |
| D-017 | Active, Ф4. Weekly headroom order, then config order. |
| D-018 | Active for stopping defaults. The generic `wait` default is implicitly contradicted for Ф3 by FR-66 and D-109. |
| D-019 | Active. CLI and Discord gate answers, HQ answers later. |
| D-020 | Active, Ф4. Claude/Codex baseline, agy gated by fixtures. |
| D-021 | Active, Ф4. Self-deploy requires zero active runs. |
| D-022 | Active. Paused intake queues by default. D-121 gives replay precedence over the opt-out. |
| D-023 | Active. Roles bridge in config ahead of role manifests. |
| D-024 | Active. Ф3 HQ read-only tasks panel after step 12. |
| D-025 | Active, Ф4. Stable opaque usage-pool IDs. |
| D-026 | Active, Ф5. HQ Agents tab moves to Faro’s API. |
| D-027 | Active in substance. ADR-0005/H2 provide the implemented generator and profile details. |
| D-028 | Active for the repo contract name. The Ф4 gate sketches are deferred for redesign under D-057. |
| D-029 | Active, Ф4. Per-model pool applicability and reserve eligibility. |
| D-030 | Active. No regex in module code or schemas. |
| D-031 | Active. UUIDv7 identity, writer sequences and hex unit names. |
| D-032 | Active. Borrow, yield and bounded interactive starts are deferred. |
| D-033 | Active. Observability, typed alerts and retention. |
| D-034 | Active. Raw invocation streams, native transcript pointers and manifests. |
| D-035 | Active for TTL, secret, sequence fence and alert integration. Broad reference to hostres client-integration §1 is narrowed by D-123 and D-081. |
| D-036 | Active. Worker owns acquire. D-123 adds durable intent and pre-`started` observation. |
| D-037 | Active. One `research` declaration with three aliases. |
| D-038 | Active, pending step 2. CLI and sandbox spikes with fallbacks. |
| D-039 | Active for origin separation and ownership. The scheduling interface is amended by D-114. |
| D-040 | Active. Enum `CHECK`s match schema vocabulary. |
| D-041 | Superseded by D-057. |
| D-042 | Active. Ban covers repo packages and tests. |
| D-043 | Active. Lease loss stops the active run. D-103 defines the release exception. |
| D-044 | Active. Discord notifications and the wall budget stay in Ф3. |
| D-045 | Active, Ф4. Verified rollback gives `done(rolled_back)`. |
| D-046 | Active. Ф3 uses one Claude account without pools. |
| D-047 | Active. Invocations are the usage source. |
| D-048 | Active for whole-need leases, confirm, cancel-by-request and event cursors. D-123 governs when to replay versus look up. |
| D-049 | Active. Vendor the broker contract byte for byte. |
| D-050 | Active. Durable intent, probe and one resulting event. D-123 supplies the hostres-specific settlement behavior. |
| D-051 | Superseded by D-064, then D-074. |
| D-052 | Active, Ф4. Stopped self-deploy window and idempotent repo entry points. |
| D-053 | Active for deterministic derived IDs, unit-owned watchdogs and leasing every payload. Run-dir submit intent and the claim that every stage uses `light` are implicitly contradicted by D-123 and D-117. |
| D-054 | Active. Cross-family review, with the later tier direction in D-097. |
| D-055 | Active as the baseline role allocation. D-106 and D-112 govern their stated periods and scopes. |
| D-056 | Active. CLI versions are managed by automation Ansible. Treat `0.172.0` as the recorded initial Codex pin. |
| D-057 | Active. Current-phase contracts and migrations only. |
| D-058 | Active. Deadlines live on their owners. |
| D-059 | Active. Deferred workspaces/comments/report and embedded manifest read model. |
| D-060 | Active. Ф3 scope cuts. The deferred Faro-facing SSE stream is distinct from the hostres SSE subscriber. |
| D-061 | Active. Persist lease views, use events as triggers, act on release receipts. |
| D-062 | Active. Atomic retry creation, exit 69 mapping, admission fence and owner-based GC. |
| D-063 | Active, Ф4 design constraint. Prevent stale deploys and resolve self-deploy recovery ordering. |
| D-064 | Superseded by D-074. |
| D-065 | Active. Three durable wait buckets plus broker attribution. |
| D-066 | Active as the design-round stopping policy for the original phase. D-112/D-113/D-122 govern later reviews. |
| D-067 | Active for the original baseline. H1c is the later hardening endpoint under D-122. |
| D-068 | Active, amended by D-115/D-123. Generation reset is fenced and survives interrupted rescans. |
| D-069 | Partly superseded by D-123. Resolve-before-`started` stays. SQLite replaces an unresolved `lease.json`. |
| D-070 | Active. One stable path/intent per logical delivery. |
| D-071 | Active. Deliver job carries the validated research result. |
| D-072 | Active. Start claim checks run state and stop presence atomically. D-118 adds pending-only claims. |
| D-073 | Active. Recorded cancel wins while a valid late result remains readable. |
| D-074 | Active. Fourteen base implementation runs, broker gates and the exit matrix. |
| D-075 | Active. Bounded, strict schema-driven decode. |
| D-076 | Superseded by D-078 and D-081. |
| D-077 | Active. Step-local acceptance and isolated worktrees for parallel steps. |
| D-078 | Active for the types leaf. Pin superseded by D-081. |
| D-079 | Active. Pure dependency closure excludes JSON, reflection and IO. |
| D-080 | Active. Reuse hostres codegen/validation architecture. |
| D-081 | Active. Pin `9b0b43d` and explicit `wait_timeout_s: null`. |
| D-082 | Active. Pinned drift fails. Unrelated checkout-HEAD drift skips. |
| D-083 | Active. UTC wire format and default session TTL 300 s. |
| D-084 | Active. Exhaustive lint, generated registry and output checks, refined in H2c. |
| D-085 | Active. Exact `Decimal` for schema numbers. |
| D-086 | Active. UTC-only allowed time operations in core. |
| D-087 | Active. On-disk `faro-endpoint` format. |
| D-088 | Active. No regex-valued lint exclusions. |
| D-089 | Active. Linux-only broker. Future macOS Faro worker uses Faro slots. |
| D-090 | Active. QF1001 remains enabled. The old “in review” status is stale. |
| D-091 | Active. Loader outside core and typed settle rules. The old “in review” status is stale. |
| D-092 | Active. Decision log and status update workflow. The cleanup will relocate the decision log. |
| D-093 | Active, pending the git-fixture path. Isolate global/system Git config and hooks. |
| D-094 | Active, partly pending. One check level, warnings at 60 s per package / 3 min total, split reconsidered above 3 min. |
| D-095 | Active as a deferred decision. Nightly native fuzzing awaits scheduling. |
| D-096 | Active from step 4. Spec-and-tests gate and negative-input checklist. |
| D-097 | Active, Ф4 direction. Typed review findings, role invariants and tier presets still need design. |
| D-098 | Active. Invalid typed successes settle as `invalid_output`. |
| D-099 | Active. `limit` without reset time is `protocol_error`. |
| D-100 | Active. Checked time overflow returns empty output and an error. |
| D-101 | Active. Mispaired gate payload → `schema_invalid`. Ref/route mismatch → `invalid_transition`. |
| D-102 | Active. Retry/resume pins the predecessor route identity. |
| D-103 | Active. Only `client_release` is Faro’s own lease-release exception. |
| D-104 | Active. Gate option table generated from schema. |
| D-105 | Active. Deterministic smallest `(instance path, keyword)` diagnostic. |
| D-106 | Active through the recorded 2026-12-03 reset where applicable. D-112 now governs critical review roles and self-review. |
| D-107 | Active. General fail-closed/crash-only handling, with silent corruption fixed and exotic cases recorded. |
| D-108 | Partly superseded by D-109/D-110 on metadata stripping, delivery ref overflow and the default exception. Identity and time rules remain active. |
| D-109 | Active. Per-component metadata, typed text, stopping-only defaults and the shipped `cancel` exception. |
| D-110 | Active. Schema-exact checks, signed zero, ref representation, attempt order and generated decision rules. |
| D-111 | Active. Shared constraint table. H2 extends it to cover membership/uniqueness and full-schema length keywords. |
| D-112 | Active. Critical approval or Dima acceptance, exotic-only verification disposition and no self-review. D-122 adds the cap. |
| D-113 | Active for read/apply audits. The design escalation remains subject to D-122’s two-round cap. |
| D-114 | Active as amended by D-121/D-123. One decision per writer transaction, shared evaluator, matched waits and startup integrity. |
| D-115 | Partly superseded by D-120/D-123. Keep stop interruption, aggregate persistence and crash-final history reset. Retire coordinator transfer, terminal bit and filesystem scans. |
| D-116 | Active as amended by D-121. Canonical SQLite time and exact cost storage. H2 lands the schema/query/core portion. |
| D-117 | Active. Slot drain-down, schema-generated profiles and worker-owned repo overrides. |
| D-118 | Active as amended by D-121. Startup requeue, pending-only dispatch and finish-anchored maintenance cadence. |
| D-119 | Active as amended by D-121. Durable write replay, bounded slug and delivery preflight. |
| D-120 | Active as simplified by D-123. Reconcile both submit and systemd job outcomes, and retain session references. |
| D-121 | Active as amended by D-123. Unified replay identity, matched live wait, contract alignment and G-2b/R-11 placement. |
| D-122 | Active. Existing primitives first, at most two reviews per step. |
| D-123 | Active. SQLite submit intent plus unbounded idempotent reconciliation. Runtime wiring still belongs to later steps. |

Source: [Faro decision log](faro-wt/hardening/docs/decisions.md).

### 3. Contradictions to resolve during consolidation

| Competing statements | Resolution |
|---|---|
| ADR-0001 §9 and `phase-3-slice.md` Vocabulary say `a7876d2`. ADR-0003 §8 maps to `contractv1`. | `PIN.json`, ADR-0005 and D-078/D-081 win. Use pin `9b0b43d`, `contractv1/types` for pure consumers and explicit null timeout. |
| ADR-0003 §3 says `format: uuid` for UUIDv7, §8 still describes the step-1 generator target, and Consequences puts all lengths in semantic checks. | Follow actual schema formats, ADR-0005, D-111 and H2c. The full research schema has length keywords. The agent wire copy describes the same limits. |
| ADR-0001 §13, D-053, D-069 and Open Questions §Decided locate worker intents in the run dir and allow generic `failed(unreconciled)`. | D-123 / ADR-0006 §1.2–§1.3 win for hostres submits. SQLite holds the unresolved intent. `lease.json` records the resolved lease before spawn. Keep the generic classification where its own recovery contract uses it. |
| ADR-0001 §9 says release only after unit inactivity and describes the ended-session view as final. ADR-0006 §1.2 and G-2g permit cancel-path release before stopping the late unit. G-2e can find an old lease still `draining`. | Use completion release after inactivity on the normal path. Use G-2g for the cancellation race and require job reconciliation plus inactive unit before `stage_run.ended`. Watch a `draining` view to terminal and retain its session reference. |
| ADR-0001 §9 says lease loss after leaving `granted`. FR-101 and D-103 also cover a starting run whose queued lease terminates. | D-103 wins. In `starting`/`running`, `unknown` or a state outside `queued`/`granted` triggers stop unless the applicable ending is `client_release`. |
| ADR-0001 §9 and `work-types.md` §1.4 define two profiles. D-053 can be read as requiring `light` for every stage. | D-117 and `x-faro-resource-profiles` win. `execute` uses `agent`, vault delivery uses `light`. |
| FR-42 says broker wait reasons are computed at read time. Hostres FR-35/36/39 and ADR-0001 §5 publish decision-relevant reasons and fold time in the writer. | The broker owns reason publication and attribution. Faro reads the broker view and attaches matching live detail under D-121. |
| FR-40 says payload runs “only while” confirmed granted. FR-101 and hostres FR-17 permit a live payload while the lease drains after loss. | Confirm is the entry fence. Drain retains the charge while Faro brings the unit to inactivity. Preserve both guarantees. |
| FR-88 implies hostres leases on future macOS workers. D-089 says those workers use Faro slots. | D-089 wins for the stated macOS scope. FR-88 is future-phase material. |
| ADR-0004 §1 says absent `exec.json` proves the payload never entered. ADR-0006 §1.4 identifies the post-confirm crash window. | ADR-0006 wins on the limits of the evidence. Collector precedence remains a step 8–9 design/test obligation. |
| Status **Next** calls H2 future and says the old acceptance suites stay untouched. The branch contains H2 implementation and separate `h2b`/`h2d` test commits. | Record the landed H2 primitives and test-author amendments. Keep `core/queue`, engine, worker, lease watcher and API runtime wiring in their assigned steps. |
| D-119 originally describes `TaskByIdempotencyKey` for intake. D-121 and FR-3 require one actor/key namespace. | D-121 wins. Check cross-endpoint identity before the pause/admission rule and reproduce prior domain-error status on replay. |
| D-113 prescribes design review after two repeated findings. D-122 caps review rounds including design. | Apply D-113’s boundary audit and D-122’s merge-or-Dima disposition at the cap. |
| Plan-of-record journal first allows regex for ID formats and later withdraws it. It also describes class aging for hostres and v1 active until migration. | Apply the final no-regex entry, Faro D-016 for v1, and hostres D-016 for broker FIFO. Faro task aging in FR-22 is a separate scheduler rule. |

Sources: [Faro ADR-0001](faro-wt/hardening/docs/adr/0001-faro-architecture.md), [ADR-0003](faro-wt/hardening/docs/adr/0003-contracts-and-codegen.md), [ADR-0004](faro-wt/hardening/docs/adr/0004-agent-runs.md), [ADR-0006](faro-wt/hardening/docs/adr/0006-f3-hardening-and-ownership.md), [scenarios](faro-wt/hardening/docs/acceptance-scenarios.md), [pin](faro-wt/hardening/contracts/hostres/PIN.json), [plan journal](/home/shiftuia/second-brain/areas/self-hosted-services/shuffler-v2-plan.md:253).

### 4. Nuances that must survive

| Source | Preserve | Target |
|---|---|---|
| ADR-0001 §§1–4, `db.md` | Component import boundaries, input/derived event separation, one owner per column group and deferred event FKs keep state, events and outbox replayable together. | ARCHITECTURE |
| ADR-0001 §2, D-053 | Derived UUIDv7 values use input identity plus one deterministic cursor across aggregates and notifications. Writer sequences order and fence. | INVARIANTS |
| ADR-0002 §§1–4, reviews 0001–0003, v1 findings map | Own the task store. Separate task and run lifecycle, typed waits and typed gates. Hermes stays an archive. Prose, status text and cost figures never drive decisions. | SPEC |
| ADR-0002 §4, D-104/109–111, H2c | One open gate per task. Only a stopping default fires automatically. A shipped timed decision can use the reserved `cancel` outside agent options. Generate option semantics, membership, uniqueness and wire guidance from the source tables. Check fixed option order. | INVARIANTS |
| ADR-0001 §6, D-099/102/108–110 | Retry derives successor in the same transaction. Transient waits 60 s then 300 s, limits use reset time, missing reset is protocol error, and resumed route identity comes from the immediately preceding attempt. Fresh session/gate resumes have the documented exceptions. | SPEC |
| ADR-0001 §§5–6, G-1/G-2, D-073 | A recorded cancel keeps a valid late result for inspection and prevents delivery, successor, retry or gate. Unit query errors keep the run alive and alert. | INVARIANTS |
| ADR-0003 §§2–6, step-06 report, review 0003 | A 1,098-line phase overlay multiplied fixes across four phases. The cut took design lines **13,216 → 6,338**, live/all contract files **33 → 15**, and Ф3 tables **16 → 10**. The old overpacked steps were estimated at **1.5–2.5 runs each**. Keep those as dated scope rationale. | ARCHITECTURE |
| ADR-0003/0005, reviews 0005–0006 | Full schema plus restricted agent wire profile. Tagged nullable payloads avoid unsupported unions. Deterministic generation, zero-import leaves, one validated token tree, 1 MiB lowerable cap, 32-byte number literals, 64-byte excerpts and 256-byte errors avoid drift and unbounded input. | ARCHITECTURE |
| Reviews 0010–0015, D-098/D-100/D-108–111 | Reject malformed incoming results loudly, reject corrupt loaded aggregates before transition, and retain independent valid metadata. Drop every invocation for a duplicated `n`. Preserve signed zero normalization, contiguous attempts and Unicode rune bounds, with limits **4,000 / 64 / 200** for question/ID/label. | INVARIANTS |
| ADR-0006 H-1/H-2, trap verification, H2c | Mixed-width RFC 3339 caused a next-deadline miss at **1 ns** and `.5Z`/`.50Z` inequality. Use fixed **30-character** UTC in storage and query args across the final **nine** queries. Exact `TEXT` costs avoid float rounding and preserve values such as `1e400`, with all-null totals remaining null. | ARCHITECTURE |
| ADR-0006 H-3/H-4, D-117 | Slot override `0..64` can drain below active use. At zero, non-agent delivery can continue. Profiles are `work`/1 CPU/3,072 MiB and `work`/1 CPU/512 MiB, both GPU `none`. Worker alone reads and validates the Git repo override. | SPEC |
| ADR-0006 §§1.1/1.4, review 0016 | One snapshot and one schedule decision per writer turn. Read-side wait uses the same evaluator. Attach hostres detail only for a queued sample with matching lease and generation, including `lease_gen` when set. Reject missing/disabled pinned accounts on startup with conflicting IDs. | INVARIANTS |
| ADR-0006 H-5/H-6, trap verification | Pending-only dispatch prevents live-row page starvation and re-claim. Startup requeue preserves attempts. Stop bypasses start serialization. Every scheduled finish advances cadence, including failure. Operator/pre-migration runs do not seed the schedule. | ARCHITECTURE |
| ADR-0006 H-7, review 0016 | Actor/key reuse can collide across endpoints. Syntax errors and pre-persist intake rejections consume no key. Valid non-intake domain rejects consume the key and replay the original mapped HTTP error. Ignore generated fields when comparing caller identity. | SPEC |
| ADR-0006 §§1.2–1.3, G-1i/G-2g/R-9, review 0016 | Prefer FR-10/27 and SQLite over a coordinator, bounded `unreconciled`, terminal bit or filesystem scan. A late D-Bus start reply requires live job/unit reconciliation. Persist `rescan_needed`, fence by generation, accept pre-start observations and preserve a terminal view after restore. | ARCHITECTURE |
| ADR-0004 §§1–5, G-6, trap verification | Unit owns watchdogs and byte streams. Retain distinction between no confirm, confirmed-before-`exec.json`, and true payload exit. Keep one repair invocation, per-invocation partial accounting and typed classification. Collector precedence remains open for steps 8–9. | ARCHITECTURE |
| ADR-0004 §§5–7, G-9 | Manifest is about **1 KiB** without transcript text. Logs stay ≥30 days, manifests indefinitely. Temp and workspace GC use a terminal owner mark, including crashes before `job.json`. Unix socket names need a short path (≤108 bytes). Workspace baseline/human-edit attribution remains step 10. | ARCHITECTURE |
| `work-types.md` §1.5, ADR-0006 H-8, G-3 | Stable per-task path uses task creation date and first intent across midnight and `notes_dir` changes. Preserve the **64 ASCII-character** Cyrillic-aware slug, **471-character** ref / **512-character** joined bound, no mutation before validation, three non-fast-forward retries, fetch-before-repush and original SHA on recovery. | SPEC |
| Exotic register X-12–X-15 | Carry the corrupted `resumed_from` route risk, non-shipped fixed-default wire gap, duplicate-invocation oracle gap and explicit rejection of legacy invalid option IDs on non-shipped graphs. Preserve their current dispositions under D-107. | decisions |
| Reviews 0003/0016, phase slice, step-07 report | Record why broker gates are per capability and why worker/runner/realproc were split. The gate is **10 real research tasks** visible in read-only HQ after the kill matrix. | SPEC |
| D-112/D-113/D-122, H1/H1c | Auditing a read/apply split is a review duty. Reuse existing idempotency, lookup and fail-closed boundaries. Raise remaining material risk after one review and one verification. | decisions |

Sources: [ADRs](faro-wt/hardening/docs/adr), [reviews](faro-wt/hardening/docs/reviews), [step-06 measurements](faro-wt/hardening/plan/06-report.md:15), [H2 completion spec](faro-wt/hardening/specs/0003-h2-hardening.md), [work types](faro-wt/hardening/docs/work-types.md), [exotic register](faro-wt/hardening/docs/exotic-failures.md).

### 5. Draft documents

#### `INVARIANTS.md` full draft

> # Faro invariants
>
> - The core is deterministic and pure. Decisions read typed, validated input. Unknown local enums, config keys, CLI shapes and invalid loaded state fail closed. Module code and schemas contain no regex.
> - UUIDv7 identifies. Writer sequences order and fence. One writer transaction applies each input and its derived effects and outbox rows. Each scheduled decision uses a fresh snapshot in its consuming transaction. Read-side waits use the same evaluator and one read snapshot.
> - An actor/key has one request identity across the write API. Resolve replay before current admission checks, reproduce the original outcome and reject conflicting identity. A recorded cancel prevents follow-on work. A retry has a contiguous attempt number and keeps its required route pin. Capacity reductions block new admission while holders drain.
> - Every external effect has durable intent, a recovery probe and one resulting event. Startup requeues unfinished dispatches without erasing attempts. Stop interrupts start. A run ends only after its unit is inactive and any late start job has settled. An unavailable liveness check keeps the run live and alerts.
> - Hostres is mandatory on the supported Linux execution path. Every payload uses one whole-need lease and confirms inside its lease placement. Depend on hostres FR-6, FR-10, FR-15–27, FR-35/36/39, FR-60–67 and FR-85–91. Persist the session and request ID before submit. Replay the stored body in the same session or use authenticated FR-27 lookup after it ends. Reuse the key in a new session only after confirmed absence in the current history.
> - Pin outbound hostres schemas. Project received enums explicitly. Use lease views by `(history_gen, rev)` and SSE cursors by `(instance_id, seq)`. Keep retiring credentials and run data while an intent or lease is open. Commit the history reset and finish its baseline rescan before watchers resume.
> - Use canonical UTC SQLite time and exact invocation costs. Validate vault refs and front-matter before external mutation. Keep the first delivery path through retries. Keep raw CLI streams and transcript references private. Collect only owned files and preserve manifests.

#### `AGENTS.md` full draft

> # Working on Faro
>
> Read `README.md` first. Then use the task map.
>
> | Task | Start here |
> |---|---|
> | Change behavior or an API | `SPEC.md`, `INVARIANTS.md`, then the relevant schema and examples in `contracts/` |
> | Change scheduling, state, SQL or recovery | `ARCHITECTURE.md`, `INVARIANTS.md`, `db/migrations/`, `db/queries/` and the relevant spec-lite |
> | Change a work type, runner or delivery | `SPEC.md`, `ARCHITECTURE.md`, `config/work-types/` and the worker/job/result contracts |
> | Change hostres integration | `INVARIANTS.md`, `contracts/hostres/PIN.json`, then the broker’s current spec and contract |
> | Review a decision or trace an old failure | `decisions.md` first. Use `docs/archive/` for historical evidence. |
>
> Write a short spec-lite with numbered ACs. Land contract and DDL changes before logic. Keep acceptance authoring in a separate run. The implementer leaves `acceptance/` to its author. Apply the spec-and-tests gate and review rules in `decisions.md`. Run `make check` before committing. Regenerate with `make contracts` when changing schemas.
>
> Use the vault plan’s accepted decision journal. Raise a real conflict in the step result’s `questions` with evidence and an alternative. Record new decisions in the same commit and update the implementation record at merge.
>
> Keep v1, Hermes and the host read-only. Automation owns host configuration. Write repo material in English. Follow the step branch workflow, push completed changes as directed by the step and never force-push.

#### `SPEC.md` outline

1. Current scope, terms and Ф3 exit criteria
2. Intake, API identity, task state and gates
3. Work declarations, roles, permissions and `research`
4. Scheduling, capacity, route pins and retry behavior
5. Hostres lease, cancellation, restart and recovery guarantees
6. Worker execution, capture and vault delivery
7. Read API, observability, maintenance and retention
8. Non-functional requirements and stable FR/NFR index

#### `ARCHITECTURE.md` outline

1. Components, lifecycle ownership and dependency boundaries
2. Schemas, strict decode, codegen and pinned broker types
3. SQLite ownership, transactions, exact values, event log and outbox
4. Scheduler, read snapshots, route/config checks and deadline computation
5. Hostres sessions, submit reconciliation, view projection and history reset
6. Worker/systemd lifecycle, collector, sandbox and owned files
7. Vault delivery protocol, probes and recovery examples
8. Operations, test seams and release gates
9. Rationale alongside each design, including rejected alternatives and dated measurements

### 6. Faro dependencies on hostres

This is the dependency list behind the hostres bullets in Faro’s draft invariants. The references in the middle column are **hostres** requirement numbers.

| Broker guarantee | Authority | What Faro relies on |
|---|---|---|
| Same-UID client socket, tenant authentication, version negotiation and opaque IDs | FR-1/2/9/79, NFR-12, contract README “Messages” and “Ids and order” | Faro opens tenant `faro` through the client socket, persists the bearer secret privately, pins v1 and treats an incompatible major as unhealthy. Lease `seq` fences. |
| Stable session across client restart | FR-3/4/6/60/61, D-022/D-073, client integration §0–1 | Use `bind_peer=false`, TTL **300 s**, heartbeat every **TTL/3**, and resume with the stored pair and returned TTL. On real session end retain the retiring secret and reconcile the leases. |
| Same-session idempotency | **FR-10**, FR-11, FR-65, D-071 | Stable `start_job.id`/`request_id` and the normalized stored request recover a lost reply. Different canonical body conflicts, replayed rejection remains a rejection and another session creates a distinct request. |
| Authenticated lookup after session end | **FR-27**, FR-25, NFR-14 | Lookup by old `(session, request_id)` without creating a lease. Terminal views remain available for the **180-day** retention window. Require a confirmed `unknown_lease` in the current generation before reusing the key in a new session. An outage or expired session credential supplies no such evidence. |
| Cancel by request and release replay | FR-15–17/24/25, contract README “Replay, cancel by request, sessions” | In the current session replay then release `abandoned`. A delayed submit hits the same cancelled/released lease. `draining`, `410` and `409` require reading that lease’s continuing or final view. |
| Whole-need resource grant and queue semantics | FR-12/13/19/30–39/40–44/47/50, D-005/D-079 | Faro uses `work` and unbounded queue wait expressed as explicit null. Broker owns class/FIFO admission, wait ordering, contention reasons and GPU exclusion. Grant env carries CPU, memory, GPU, thread settings and placement. Nested work may reuse the grant within its declared need. |
| Placement and entry fence | FR-20/21/40/44/47/49, client integration §0 | `hostres exec` confirms inside the current verified granted slice. A stale start cannot enter the payload after release or loss. `77` denotes denied start, `69` unavailability or exhausted recovery retries, and `2` argv/env/pre-exec failure. Lease view plus worker evidence distinguish payload exits and the post-confirm crash window. |
| Continuing accounting on loss | FR-17/18/23/50/62/66, hostres D-005/D-095 | A populated draining slice remains charged. Faro owns its unit stop and waits for inactivity before a successor. Broker provides terminal accounting when drain completes. |
| Revisioned views and receipts | FR-22/26/35/36/39/87/88, D-046/D-048 | Long-poll by `rev`; events trigger `GET`, since event payloads lack `rev` and `confirmed_at`. Preserve final waits on every queue exit and usage after a grant. A reset receipt can have `measured=false` in cgroup mode and still carry wall time and waits. |
| Restore and status discovery | FR-65/79/85/86, D-029/D-041 | Resume SSE by the last event’s `(instance_id, seq)` and dedupe by `(host_id,event_id)`. `410 cursor_unknown` warrants a new baseline. Status provides non-terminal leases for the rescan, including broker-held leases of terminal Faro runs. |
| Recovery availability and modes | FR-60–63/67/76–78/91, D-067/D-084/D-095/D-097 | Phase A is the initial HTTP barrier. Cgroup confirmation depends on current verification. Terminal cgroup mutations can defer in phase B. Faro waits through broker outage, leaves live units running and never switches the broker to slots automatically. Linux slots give the same API with weaker placement enforcement. |
| Health, metrics and notification | FR-86/89–92, D-024/D-033, client integration §1 | Read broker health and metrics. Counters scope to the daemon start. Import one notification per warning/alert event and advance the cursor for info events as well. |
| Go client and step gates | FR-96, D-071/D-072/D-078/D-080, ADR-0001 §16, S-16 | Strict outbound and lenient inbound decoding, portable model leaf, safe retries and typed unknown outcomes. Hostres step 1 gates Faro step 1, step 3 gates Faro step 7, step 4 gates Faro step 8, and step 5 gates real-host checks including Faro steps 10 and 14. |

Sources: [hostres PROJECT_SPEC](hostres-wt/step4/docs/PROJECT_SPEC.md), [hostres contract README](hostres-wt/step4/contracts/README.md), [client integration](hostres-wt/step4/docs/client-integration.md), [hostres ADR-0001 §16](hostres-wt/step4/docs/adr/0001-hostres-architecture.md:139), [Faro phase gates](faro-wt/hardening/docs/phase-3-slice.md:32).


## hostres dependencies
### 6. Faro-facing handoff

The Faro section lists the dependencies from the consumer side. In hostres’s new `SPEC.md`, keep the producer guarantees and stable IDs for the session lifecycle, FR-10 replay, FR-27 lookup, placement and confirm, revisioned reads, terminal receipts, status, SSE and client compatibility. Keep the 4k gaps visible until their disposition is recorded. Faro’s session-file shape, submit intent, generation and worker-unit lifecycle belong in Faro’s architecture. [Hostres PROJECT_SPEC](hostres-wt/step4/docs/PROJECT_SPEC.md), [hostres contract README](hostres-wt/step4/contracts/README.md), [Faro ADR-0006](faro-wt/hardening/docs/adr/0006-f3-hardening-and-ownership.md), [review 0018](hostres-wt/step4/docs/reviews/0018-f2-step4j-review.md).
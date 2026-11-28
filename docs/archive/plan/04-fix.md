> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 04: apply the review and the decisions (design fix, no Go code)

**Goal:** bring faro's design package to "ready for Ф3". Inputs are the independent review (`docs/reviews/0001-design-review.md`), the decisions below, and the fixed hostres package (`~/dev/hostres`, after its step 04). Dima reviews the result together with hostres.

## Decisions (binding)
1. **Apply the review.** Fix the blockers F-17, F-18 and F-23 first. Then apply every major, minor and nit finding, or reject it with a reason in the fix log. The review's open questions are accepted with its defaults:
   - **F-2:** hostres lease acquisition moves to `Worker.Prepare`.
   - **F-6:** one `research` declaration, with the three plan names kept as intake aliases.
   - **F-32:** Ф4–Ф6 schemas go to `contracts/next/`, and migrations are split by phase, so that Ф3 carries only its own vocabulary.
   - **F-34:** a read-only spike in Ф3 checks the systemd user-unit sandboxing properties, with the documented fallback if they are missing.
   - **F-24:** a spike in Ф3 checks claude `--json-schema` together with stream-json and `--resume`. Record the fallback in the ADR: `--output-format json` per invocation, plus the separate raw capture.
   - Also add `plan/03-report.md`: a 5-line pointer to the review.
2. **Ids and ordering** (lesson from hostres review H-1):
   - identity ids are UUIDv7 (`format: uuid`), generated **outside** the pure core and passed in (F-29);
   - ordering, cursors (`since=`) and fencing use writer-assigned integer sequences;
   - systemd unit names never contain a dash-separated UUID; use 32 hex characters or the sequence.
3. **No regex anywhere** (Dima's rule):
   - remove every JSON Schema `pattern` and `patternProperties` (79 today), and use `format`, `enum`, structure or integers instead;
   - add an NFR: no `regexp` import anywhere in the module (forbidigo/depguard), and schema `pattern` forbidden (checker);
   - update `AGENTS.md`, with that line added under Ground rules;
   - any place that still seems to need a regex goes to `docs/open-questions.md` for Dima. Do not apply it.
4. **Quota pools per model:**
   - `pool.applies_to`: the models or model families the pool limits. A pool with no `applies_to` limits every model of its account;
   - a candidate `(cli, model)` on an account is eligible only if **every** pool that applies to that model is fresh and above its reserve;
   - a cooldown on `(account, pool)` blocks only the models that pool applies to;
   - cover the real cases: Claude weekly all-models plus a per-model weekly limit (for example Fable), and agy Gemini Pro versus the other models;
   - `/v1/routing` and the HQ panel read model show, per account × pool: remaining, reset time, reserve, snapshot age, applicable models, and quota spent per task/stage when the CLI reports it.
5. **Observability is first-class.** Add an ADR section "Observability" and FR/NFRs for:
   - structured JSON logs (timestamp, seq, task, stage-run and command ids) and their retention;
   - the per-task stage timeline;
   - run time versus wait time per reason;
   - tokens and cost per invocation, stage run, stage and task;
   - quota consumption per pool over time;
   - hostres usage per lease, read from the hostres summary endpoint;
   - `/health`;
   - alert events.

   Keep it small, built on the event log and read queries.
6. **Agent session capture** (analysis: `~/second-brain-data/self-hosted-services/shuffler-reset-2026-11/F-session-archive.md`; read its "hooks" section). Ф3 includes:
   - stdout and stderr saved byte for byte per CLI invocation. These files are also the NFR-18 replay corpus;
   - a native transcript **pointer** (path, sha256, byte range added by this run), not a copy;
   - `contracts/run-manifest.v1.json` (`faro.run-manifest.v1`, about 1 KB, no message text), written atomically per stage run;
   - partial usage, and usage per invocation;
   - the CLI's actually used model, and codex reasoning tokens;
   - retention: raw CLI logs at least 30 days, manifests never deleted;
   - CLIs run with the account's home (`CLAUDE_CONFIG_DIR` / `CODEX_HOME`), not a per-run home that GC deletes;
   - transcripts are 0600 and are never served by the API, HQ or Discord.

   Deferred, and named as such in the ADR: the normaliser, analytics, and conversation-archive ingestion (Ф4).
7. **hostres alignment.** Read the fixed hostres ADR and contracts. Model the faro client side exactly: the session with its secret, re-claim after a faro restart, integer seq and fencing, typed wait reasons passed through. Interactive borrow and GPU yield are **deferred** in hostres, so remove every yield dependency from faro (events, `FR-47`, GPU step bounds). faro is a `work`/`prod` client.
8. **agy:** version 1.5.18 has `--json-schema`. Record in the ADR that agy uses native mode if its fixtures pass, otherwise file mode.

## Deliverables
- Updated ADR-0001 and ADR-0002, plus ADR-0003 if step 02 created it. Each stays at about 250 lines or fewer.
- Updated `PROJECT_SPEC.md`, `work-types.md`, `db.md`, `contracts/` (with `contracts/next/`), `config/work-types/`, `db/migrations/` (split by phase), `db/queries/`, `docs/v1-findings-map.md` (rows stay mapped), `AGENTS.md` and `docs/open-questions.md`. The open questions are only real decisions for Dima, each with a default.
- `docs/phase-3-slice.md`: the exact Ф3 vocabulary after the cuts (tables, events, commands, contracts, declarations), together with an ordered list of Ф3 implementation steps. Each step is about one agent run, with its spec-lite topic.
- `plan/04-fix-log.md`: one row per F-n (applied / rejected with reason) and one row per decision 1–8.
- `plan/04-report.md`, including the final counts: tables, events, commands, contracts, declarations — total and Ф3.

## Acceptance
- AC-1: every F-1…F-36 and every decision 1–8 has a fix-log row.
- AC-2: `grep -rn '"pattern"\|patternProperties' contracts config` returns 0 lines; the validator passes; show both.
- AC-3: every migration file's Up part loads in order into an empty SQLite database without errors; every enum is a CHECK.
- AC-4: there are no yield or borrow artefacts in faro. Show the grep.
- AC-5: a worked routing example in ADR-0001 §7. One Claude account has pools `weekly-all` (applies to all) and `weekly-fable` (applies to `claude-fable-*`), and `weekly-fable` is below its reserve. Show that Opus is eligible and Fable is not, and what `/v1/routing` returns.
- AC-6: there is no Go code; everything is committed and pushed; nothing outside the repo was changed.

## Addendum (Randy, after hostres step 04 landed at 899e1f7)
- hostres is fixed: read `~/dev/hostres/docs/adr/0001-hostres-architecture.md`, `contracts/`, and **`docs/client-integration.md` §1**. That section lists exactly what faro must change on its side (H-29): lease_id is a UUID known at enqueue, fencing_token = lease seq, no slice pattern, no per-lease ttl_s/preemptible, add profile_key and max_hold_s, contract id `hostres.v1`, endpoint `format: uri`. Apply all of it.
- Accepted hostres defaults: faro session TTL 300 s; hostres alerts reach faro via `/v1/events` from Ф3; queue order inside a class is FIFO by lease seq (no aging score).

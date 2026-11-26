# Open questions for Dima

Status: step 01 asked; step 02 records the decisions (Randy, 2026-11-26, plan decision log). Each question had a recommended default, and the documents applied it.

| # | question | recommended default (applied) | why it matters |
|---|---|---|---|
| Q1 | v1 keeps running until each repo moves (decision log 1), but v1's CPU tokens are invisible to hostres. How do we stop the two executors from oversubscribing the host? | hostres gets a capacity switch `reserved_external = <v1 cpu_tokens>` (actor and reason recorded) until v1 is off. This needs no change in v1. Lower it repo by repo as v1 stops. | Otherwise hostres admits as if the host were idle while v1 runs suites. |
| Q2 | When one routing candidate (e.g. claude/opus) has several eligible accounts, which account runs first? | Highest remaining weekly headroom in %, ties broken by config order. This is deterministic, and it spreads load across subscriptions without weighted random. | The alternative (strict config order) drains one subscription before touching the next. |
| Q3 | Which gates may apply their default by themselves when the deadline passes? | Only defaults that stop or wait (`reject`, `cancel`, `wait`, `not_applied`). Approvals never auto-approve. Every other gate only reminds. | This decides whether unattended nights end in cancelled tasks or in waiting ones. |
| Q4 | Should Dima answer gates from HQ (a write API), or only through Randy, the CLI and the Discord adapter? | The v1 API is read-only for HQ. Gate answers go through the CLI (Randy) and the Discord adapter (Ф5). A HQ write endpoint comes later as `/v1` additive. | A HQ write path needs auth and an actor mapping in HQ. |
| Q5 | agy (Gemini) has no native schema flag. Is it in Ф4 routing, or later? | Ф4 ships claude and codex only. agy joins in file mode once its fixture suite passes; it is already out of card routing since 24.11. | Keeps Ф4 scope tight; nothing is lost now. |
| Q6 | Self-deploy: wait until no stage run is active, or re-attach running units across a restart? | Wait for zero active runs (drain stops new starts). Add re-attach only if drains regularly wait longer than 1 h; measure it in Ф4. | Re-attach is more code on the most delicate path. |
| Q7 | While dispatch is paused, should external intake (`micro`, video-studio) be accepted and queued, or refused? | Accept and queue (tasks are stored, `paused` is a wait reason). A caller can set `reject_if_paused` per request. | Deadlines of `micro` callers. |
| Q8 | Where do role permission ceilings, default model and compatible work types live? Do we add a `researcher` role? | A faro config bridge `[roles.<id>]` now. A later agent-skills step adds these fields to `role.yaml`. `research.*` use `dev` until a `researcher` role is written. | Roles are first-class (decision log), but `role.yaml` v1 has none of these fields. |

## Decided (step 02)
- **Q1 — Decided: not needed.** v1 runs no work while faro is built; all other work is paused. `reserved_external` is dropped. A repo's v1 work stays parked until that repo moves to faro.
- **Q2 — Decided: default.** `routing.v1` `account_order = weekly_headroom_desc_then_config`.
- **Q3 — Decided: default.** `gate.v1` rejects `timeout_policy = apply_default` unless the default is `reject`, `cancel`, `wait`, `wait_for_main` or `not_applied`; the DDL repeats the rule as a `CHECK`.
- **Q4 — Decided: default for Ф3–Ф4 (CLI and Discord adapter).** HQ answers gates later through `/v1` write endpoints. The shape is reserved now: `POST /v1/gates/{id}/answer` with an actor (`gate.v1#/$defs/answer_request`, `contracts/api.v1.yaml`). The CLI uses it first; HQ needs only a client token later.
- **Q5 — Decided: default.** Ф4 ships claude and codex; agy joins in file mode once its fixtures pass.
- **Q6 — Decided: default.** Wait for zero active runs.
- **Q7 — Decided: default.** Accept and queue with the `paused` wait reason; `task-spec.v1` carries `reject_if_paused` (409 `paused`).
- **Q8 — Decided: default.** `[roles.<id>]` bridge (`role-bridge.v1`). An agent-skills step before Ф4 adds the fields to `role.yaml` and a `researcher` role.
- **Report 01 item 5 — Decided.** A minimal read-only HQ tasks panel is an adjacent HQ step in Ф3; `api-read.v1` covers tasks, task detail, queue with wait reasons, running and gates for it.
- **Report 01 item 4 — Decided.** Stable pool ids come from the automation usage collector (adjacent step, Ф4); `pool_id` is an opaque string.

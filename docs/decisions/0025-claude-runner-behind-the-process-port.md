# 0025 The Claude runner sits behind the worker's process port

## Context
Faro runs one CLI today and more later. What is one CLI's (command line, environment, session, stream shapes, cost) must not leak into the worker, and only Faro can say whether an output fits its stage.

## Decision
- `adapters/claude` implements `worker.Process`; `cmd/faro` injects it. The worker names the runner (`claude` unless configured); the route's `cli` is the credential mode. The runner refuses either one it does not serve, before any process.
- `subscription` mode passes on no `ANTHROPIC_*`, `CLAUDE_CODE_USE_*` or `CLAUDE_CODE_OAUTH_TOKEN`: the account home alone says who the CLI is.
- Success is one `result` of this session with `is_error: false`, no API error, `terminal_reason` absent or `completed`, in a stream with no malformed line. `auth` is 401 or 403; `limit` is 429 with a rejected `five_hour` or `seven_day` window naming `resetsAt`; `transient` waits for a fixture. A typed outcome beats a watchdog, which beats `protocol_error`.
- The payload holds a result against the schema and core's semantic rules (injected as `Rules`) and asks once for a repair by resume, none once the run dir is closed or the wall budget is spent (`budget_exhausted`).
- An `interrupted` `exit.json` (before a repair turn, or a stopped payload without an outcome) keeps usage and reads as no `exit.json`.
- The CLI reports a session's cumulative cost. The runner keeps the last total beside the session in the account home and records the difference; an unknown start or a lower total records no cost, never one counted twice.
- A stall signs its run, like a loss, so the ladder resumes it before a gate.
- Rejected: a cost baseline in `job.v1` (core would sum decimals, and a lost run's spend would vanish).

## Consequences
The runner writes one directory of its own in the account home. The job does not carry `decision_auto_default`, so a `cancel` default is sent to repair even if a later declaration allows it. Flags, the transcript path and `--resume` from a retry's new workspace are unproven on a real CLI.

## Status
Active

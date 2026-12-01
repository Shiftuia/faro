# 0025 The Claude runner sits behind the worker's process port

## Context
Faro runs one CLI today and more later. What is one CLI's (command line, environment, session, stream shapes, cost) must not leak into the worker, and only Faro can say whether an output fits its stage.

## Decision
- `internal/claudecli` is the CLI's whole wire protocol (argv, environment, the stream-json reader, its watchdogs, cost accounting): a non-adapter package, so both `adapters/claude` (`worker.Process`, directly on the host) and `adapters/podman` (`worker.AgentRuntime`, through `podman exec`) frame the identical process and read identical typed outcomes from it, without one adapter importing the other. `cmd/faro` injects `adapters/claude`. The worker names the runner (`claude` unless configured); the route's `cli` is the credential mode. The runner refuses either one it does not serve, before any process.
- A `subscription` child gets only the runner's list of runtime variables, from the payload and the invocation alike, plus `CLAUDE_CONFIG_DIR` from the job's account home, which the runner alone sets: the account home alone says who the CLI is.
- Success is one `result` of this session with `is_error: false`, no API error, `terminal_reason` absent or `completed`, in a stream of strict events: every physical line, a blank one included, goes through the one strict decoder of `contract/decode` (only the empty rest after a final newline is no line; a line over 1 MiB is no event; duplicate members, lone surrogates, long numbers, non-JSON whitespace), and a line it refuses, that is no event or that names another session's id forbids success and counts for nothing: no outcome, session, usage or watchdog activity. A separately valid result of the expected session still supplies usage and cumulative cost. `auth` is 401 or 403; `limit` is 429 with a rejected `five_hour` or `seven_day` window naming `resetsAt`; `transient` waits for a fixture. A typed outcome beats a watchdog, which beats `protocol_error`.
- The payload holds a result against the schema and core's semantic rules (injected as `Rules`, under the pinned `decision_auto_default` the job carries) and asks once for a repair by resume, none once the run dir is closed or the wall budget is spent (`budget_exhausted`).
- Both streams are written to the run files as they arrive. An `interrupted` `exit.json` (before a repair turn, or a stopped payload without an outcome) keeps usage and reads as no `exit.json`.
- A session handle is recorded, and resumed, only once an event of the stream named it; the job's id of a new session is a launch hint.
- The CLI reports a session's cumulative cost; the stage-run record is its source of truth. Each invocation stores the reported total with the change the runner computed, in the writer's transaction. A resumed job carries the session's greatest committed total (`previous_total_cost_usd`); a new session starts at zero, a repair at the greater of the first turn's total and its own start. An unknown start or a lower total records no change and never becomes the baseline.
- A transcript pointer is kept only when every invocation's number is at least 1 (not yet checked for duplicates, K-69) and one confirms the session the writer's job assigned: `exit.json` is writable, so a pointer and a confirmation changed together prove nothing. The file is opened beneath the account home with every component checked; any other pointer is null in the end report.
- Rejected: a ledger in the account home (it commits apart from the record, so a crash between them loses or repeats a charge).
- A stall signs its run, like a loss, so the ladder resumes it before a gate.

## Consequences
Faro writes nothing in the account home. Core picks a baseline and sums nothing. A payload killed before `exit.json` confirms no handle: its retry starts a new session and that spend is unrecorded (X-47). Flags, the allowed variables, the transcript path and its append offsets are unproven on a real CLI.

## Status
Active

# Step 12: read API, matched broker wait, decimal sums, CLI

Entry points the tests use are listed under "Required API" in `acceptance/step12/README.md`. Reads are served on a query-only pool with an injected clock; every 200 body is decoded with `contract/decode`.

| Case | Acceptance criterion |
|---|---|
| AC-1 | All 9 read routes need a known bearer token (401 `unauthenticated`: none, malformed, unknown) whose client has `read` (403 `forbidden`), except `/v1/health`, which checks no credential; every 200 decodes against its schema; an id that names nothing is 404 (`unknown_task`, else `not_found`); a read is one `BEGIN` (one snapshot, INV-10) and writes nothing. |
| AC-2 | `GET /v1/tasks`: newest first by `seq`, default 100, `limit` 1 to 500, `before_seq` keyset with `next_before_seq` set only while rows remain and never shifted by new tasks, `state` filter, the open gate id and kind on a blocked task; any unknown state, bad bound, repeated or unknown parameter is `422 schema_invalid` (INV-3). |
| AC-3 | `GET /v1/stage-runs/{id}` is the run's document in the task detail, with invocations, usage summed over them (null with none) and a transcript pointer that is a path only. |
| AC-4 | `GET /v1/queue`: queued tasks in scheduling order with a 1-based position and waits, then every active run (a waiting retry included) with waits and usage so far; its waits equal those of the task detail (one evaluator, FR-26); an idle database serves empty arrays. |
| AC-5 | `GET /v1/events`: seq order, `since` exclusive, `task` scoping, `limit` default 100 and maximum 500, `last_seq` of the last item (null when empty) so polling has no gap or repeat; malformed query fails closed. |
| AC-6 | `GET /v1/insights/{cost,time,failure_rate}`: closed `from`/`to` window compared as instants (INV-7); cost per work type and stage over every invocation; time with nearest-rank p50/p90, broker wait summed, each claim or admit decision counted once whatever the invocations of its run; failure rate per stage kind and class; bad or missing bounds and `from` after `to` are `schema_invalid`. |
| AC-7 | Exact decimal sums per run, task and insight (INV-8): any notation, all NULL gives null, NULL beside a number adds nothing, reasoning tokens null until reported, partial sticky, `running_s` summed once per run whatever the invocation count (`TaskTotals` repeats a run per invocation), and a 32-character huge-exponent literal (X-18) never expands: the read finishes at once within an allocation budget and serves the literal or fails closed `internal`. |
| AC-8 | `GET /v1/health` (FR-80): database counts and last seq, engine lag from the host, due outbox rows and oldest age, next deadline, switches, open alerts (yellow), incompatible broker (red), `broker_warnings_24h` informational, last successful GC and backup, host facts passed through, and a host failure is `internal`, never a guess. |
| AC-9 | A `broker_waiting` wait carries the adapter's live sample only while the sample names the run and its current reservation (FR-91); otherwise `broker` is null; the stored `broker_waited_ms` is never used; no wait once capacity is held; an unanswered request is `broker_unavailable` with no sample. |
| AC-10 | R-1 through the read API: a limit failure leaves attempt 2 waiting with `retry_after = resets_at` and a `retry_backoff` wait until then; a cancel stops it at once with no command, the task is `cancelled` and leaves the queue, and nothing is admitted at `retry_after`. |
| AC-11 | The `cli` package: `task list|show`, `stage-run show`, `queue`, `events`, `insights`, `health` each send one GET with the bearer token and print the server's document; server errors print their code on stderr (status 1, no token leaked); usage errors send nothing (status 2); a failing transport or a body that is no faro document is status 1. |

## Pinned rules
1. Query errors are `422 schema_invalid`; an insight name outside the three is `404 not_found`.
2. A missing or unreadable host fact is an error, not a default.
3. The API package speaks port words only; the broker sample is opaque and passed through unchanged.

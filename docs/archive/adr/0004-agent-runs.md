> Historical, not authoritative. Current: docs/ARCHITECTURE.md §6.

# ADR-0004: agent runs — execution, capture, sandbox

- Status: proposed (step 04; step 05: X-1, X-3, X-5, X-7, X-18, X-19; step 06: G-1, G-2, G-6, G-9, G-16; step 07: V-3, V-4, V-9, V-14; amended 2026-11-28 by [ADR-0006](0006-f3-hardening-and-ownership.md) H1/H1b/H1c)
- Date: 2026-11-26 (amended 2026-11-28)
- Inputs: review 0001 F-14, F-24, F-33, F-34, F-35, F-36; reviews 0002 and 0003; decisions 6 and 8 of `plan/04-fix.md`; session-archive analysis `~/second-brain-data/self-hosted-services/shuffler-reset-2026-11/F-session-archive.md`; hostres `client-integration.md` §0 (exit codes); v1 `card_tmp.py`, `docker_guard.py` (read only); H1 audit (`plan/trap-hunt.md`, `plan/trap-hunt-verify.md`)
- Related: [ADR-0001](0001-faro-architecture.md) §5, §6, §9, §13; [ADR-0006](0006-f3-hardening-and-ownership.md); `contracts/job.v1.json`, `run-manifest.v1.json`, `stage-run.v1.json`

## Context
ADR-0001 fixes what a stage run is; this ADR fixes how the worker runs the agent CLI so that a faro restart never kills it, every byte it prints is kept, the CLI's own transcript stays findable, and the agent cannot touch what its permissions do not allow. The CLI flag combinations faro depends on are not all documented (F-24), so Ф3 starts with a spike with recorded fixtures.

## Decision

### 1. The worker owns the process and the run dir
- Paths are deterministic from the stage-run id: run dir `run_root/runs/<32 hex>/` (0700), workspace `workspace_root/<32 hex>/`, both given in `job.v1` `paths`, so a later attempt or the stop handler finds them.
- `Recover` (every start_job attempt after the first, and every stop_job) reads the persisted SQLite submit intent, run dir, unit by name, and lease before anything is launched. It skips `stage_run.started` when dispatch says the run already has `started_at` (G-1). Before it sends `started` it reconciles any persisted `(hostres_session_id, hostres_request_id)` without a lease id via `reconcileIntent` (ADR-0001 §9: resend `POST /v1/leases` in current `S`, or `GET /v1/sessions/S/lease?request_id=` in ended `S`, without a bound, D-123) and writes `lease.json` (V-3). A start_job whose lookup finds L terminal reports `started(recovered)` with L, then `ended(failed: lease_lost)`; one that gets `404` updates the SQLite intent to the current session `S2` and submits again within the same attempt (V-4).
- `Prepare` (IO, outside the engine transaction): create or reuse the workspace and the temp dir (§6), write `job.json`, assemble the prompt at the job's agent-skills commit, acquire a session reference on `S` and persist `(hostres_session_id = S, hostres_request_id = request_id)` in SQLite before the first `POST /v1/leases` send (ADR-0001 §9, D-123), submit the stored lease request (using `reconcileIntent` on any lost/ambiguous reply), write `{session_id, request_id, lease_id, seq}` to `lease.json`, and only then start the unit (G-2). It reports all of it in `stage_run.started`.
- **Unbounded `reconcileIntent`, local spawn mutex, and X-2/X-3 preservation (D-115, D-120, D-123, ADR-0006 §1.2).** `stop_job` immediately cancels the local `start_job` context (never waiting for a long-running Prepare or hostres wait, preserving X-2) and acquires a bounded local per-`stage_run_id` mutex covering only `lease.json` write and `StartTransientUnit` check-and-submission so a cancelled `start_job` never spawns after stop begins. On any lost/ambiguous hostres submit reply, `reconcileIntent` retries with capped backoff **without a bound** — keeping the run in its current state (`starting` or `stopping`, showing `hostres_unavailable` wait and firing `hostres_unreachable` alert after a fixed time) with no `failed(unreconciled)` and no ownership transfer; `stop_job` and restart both call the same `reconcileIntent`. On a `StartTransientUnit` timeout or ambiguous D-Bus reply while Faro stays up, neither `start_job` nor `stop_job` assumes no unit started or relies on exit 77 alone: step 8 reconciles both the lease and any in-flight systemd start job/unit (`ListJobs`/`CancelJob`/`StopUnit`/`GetUnit`) until inactive before emitting `stage_run.ended` (X-3).
- The transient unit `faro-R<hex>.service` (slice = lease slice) runs `hostres exec -- faro worker exec <run dir>`. `worker exec` starts the CLI, owns it and runs the watchdogs (stall, exit grace, wall budget), so they outlive a faro restart. Every stage kind, deliver included, runs this way.

| file | written by | rule |
|---|---|---|
| `job.json` | Prepare | the start_job payload |
| `lease.json` | Prepare | written with `{session_id, request_id, lease_id, seq}` before the unit starts (submit intent `(session_id, request_id)` is persisted in SQLite before first send, D-123); read by Recover and stop |
| `prompt.md` | Prepare | prompt bytes; `prompt_sha256` on the run |
| `exec.json` | `worker exec` | pid and start time, written before the first CLI starts: "the payload began" |
| `intent.json` | the deliver stage, before its push | in the job's `delivery_dir` (one per task, not per run), so every deliver attempt reuses the first resolved path (V-14); ADR-0001 §13; fsync'd; read before any push |
| `inv-<n>.stdout`, `inv-<n>.stderr` | the CLI, via pipes owned by `worker exec` | byte for byte, before any decoding (FR-95); the NFR-18 replay corpus; sha256 and size on the invocation row |
| `result.json` | `worker exec` | the validated stage result (temp + rename) |
| `exit.json` | `worker exec` | per invocation: exit code, terminal event seen, timestamps, watchdog cause (`stall`, `exit_grace`, `wall`) |
| `manifest.json` | Collect | `faro.run-manifest.v1` = the stage-run read model + `faro_revision`, `written_at`, `cli_home`; rewritten at the terminal state, never deleted |

- `Collect` runs only once the unit is inactive and reads the run dir first, so a run that ended while faro was down is recognised. **Exit codes (hostres CI §0, G-6).** With no `exec.json`, the code came from `hostres exec` and the payload never started:

| unit `ExecMainStatus`, no `exec.json` | lease after | class | faro then |
|---|---|---|---|
| 77 | ended, draining, or not this slice | `lease_lost` | ladder |
| 69 (daemon unreachable or `503` > 30 s at confirm) | still `granted`, never confirmed | `spawn_error`, **never `lost`** | release `abandoned`, then ladder |
| 2 (bad argv or env: a faro bug) | unchanged | `spawn_error` | release `abandoned`; signature repeats → gate |
| `Result=timeout` (`RuntimeMaxSec`) | — | `budget_exhausted` | gate |

  With `exec.json` the code is `faro worker exec`'s own and `exit.json` decides; `lost` = unit inactive, no terminal event in the last `inv-<n>.stdout`, no `exit.json` entry for it. Detailed collector precedence (the post-confirm crash window before `exec.json`, `result.json` vs. missing `exit.json`, unit `--collect` omission / `ResetFailedUnit` after commit, and multi-invocation repair accounting) is specified in steps 8–9 (`specs/0008-worker.md`, `specs/0009-claude-runner.md`; ADR-0006 §1.4).

### 2. CLI launch (claude)
`-p --output-format stream-json --verbose --json-schema <inline wire schema> --session-id <uuid>`; resume `--resume <id>`; exact flags live in the adapter and its fixtures. Session id assigned by faro before launch; `CLAUDE_CONFIG_DIR` = the job's `account_home`. The prompt goes on stdin. Role files go in project-level dirs inside the workspace (`.claude/skills`), never in the account home. No per-run home: the native transcript must outlive the run dir, and resume needs it.

### 3. Structured output (F-24, decision 8)
- **Spike (Ф3 step 2, fixtures committed):** `stream-json` + `--json-schema`; `--resume` + `--json-schema`; a run that ends without valid output; the `rate_limit_event` and rate-limited terminal shapes, **harvested from v1's recorded logs** under `~/dev/shuffler/data/logs` (read only) rather than provoked on Dima's live quota.
- **Pass:** the result is `structured_output` of the terminal `result` event. **Fallback (recorded now):** `--output-format json` per invocation, stdout still saved raw; the stall watchdog then uses process liveness and output growth.
- A missing or invalid `structured_output` gets one repair turn by resume with the validator's typed errors (an invocation of kind `repair`), then `failed(invalid_output)` (FR-29). An unknown shape is `protocol_error`.

### 4. Classification and usage
- Only the terminal event's typed fields decide (error type or code, HTTP status, reset time, `is_error`); `result` text, messages and stderr are evidence (FR-30). One table maps them to `failure_class`.
- Usage per invocation: input, output, cache read/write tokens, `cost_usd` (null when not reported), `model_reported` (claude `modelUsage` key). Without a terminal event the worker sums typed per-message usage from the stream and marks `partial: true`. Invocations are the only usage record (X-19).

### 5. Session capture (decision 6)
- **Raw streams:** every invocation's stdout and stderr, byte for byte (§1).
- **Native transcript pointer, not a copy:** at Collect the adapter resolves `<home>/projects/<mangled cwd>/<sid>.jsonl` and records `{path, sha256, bytes, offset_start, offset_end}`; not found → null, never a failure.
- **Manifest:** about 1 KB, no message text; it embeds the stage-run read model whole (G-16).
- **Retention:** raw CLI logs ≥ 30 days (`maintenance.cli_log_retention_days`); manifests never deleted; transcripts in account homes are never touched (NFR-14).
- **Privacy:** run dirs 0700, files 0600; transcripts and raw logs are never served by `/v1`, HQ or Discord.
- **Deferred:** a normaliser into a unified session format, transcript analytics, conversation-archive ingestion of faro runs by manifest (Ф4, automation).

### 6. Temp dirs and GC (F-36, X-18, G-9, D-117)
`TMPDIR=<temp_root>/t<8 hex>`, where `job.paths.temp_root` is always `config.server.temp_root` (short on-disk path, not tmpfs; unix sockets ≤ 108 bytes), and the worker is the sole reader of `origin/main:faro-contract.toml` (validating it via `contract/decode` and applying any repo `temp_root` override, or failing `protocol_error` on an invalid repo contract). The 8 hex are of `sha256(stage_run id ‖ n)`. Prepare first **reuses** a dir under `temp_root` whose `.faro-owner` names this stage run (a crash before `job.json` left one); otherwise it creates one with an exclusive `mkdir`, retrying with n + 1 on a collision, and writes `.faro-owner` (the full id, 0600). Under inode pressure it falls back to `run dir/tmp`. GC (`run_maintenance(gc)`) deletes a dir under `temp_root` or `workspace_root` whose owner names a **terminal** stage run (checked by `stage_runs.state`, not by the recorded path), so a dir from a crashed Prepare is reclaimed too; a `run_dir` is never deleted while SQLite shows an open lease (`OpenLeases`) or an unreconciled submit intent for that run (D-123); a `deliveries/<hex>` dir only once its **task** is terminal. A deliver never reads another run's dir: its job carries the execute result from `stage_runs.result_json` (V-9), so run-dir retention needs no delivery rule. It removes worktrees with `git worktree remove --force` then prunes, runs `chmod -R u+w` first, and acts only inside faro's roots (NFR-14).

### 7. Permissions enforcement (F-34)
| token | CLI tool allowlist | unit sandbox |
|---|---|---|
| `ro` | read and search tools; no edit or write tools | `ReadOnlyPaths=` workspace and live checkouts; `ReadWritePaths=` run dir, account home, temp dir |
| `web` | web search and fetch tools | as the base permission |
| always | no push, deploy, sudo or docker mutation | `InaccessiblePaths=/run/docker.sock`, hostres `admin.sock` and its token dir; a faro `docker` PATH shim that refuses mutations |

- A read-only stage is checked afterwards: tree and status unchanged, and the live checkouts' HEAD and status unchanged → else `permission_violation` (FR-58). Live-checkout baseline persistence across restarts and human-edit attribution are decided in step 10 (`specs/0010-permissions-realproc.md`); any change to `FR-58` must be an explicit amendment to `docs/PROJECT_SPEC.md` and `docs/decisions.md` in step 10 (ADR-0006 §1.4).
- **Spike (Ф3 step 2, read-only):** which of these properties a user-manager unit accepts. If they are missing, the fallback is the allowlist plus the docker shim plus the post-run checks, and `/health` shows `sandbox: degraded`.

## Later
- **Ф4:** codex (`exec --json --output-schema <file>`, session from `thread.started`, `CODEX_HOME`, reasoning tokens) and agy (native `--json-schema` if its fixtures pass, else file mode); `rw` permission; checkpoints for writable worktrees (`refs/faro/checkpoints/<hex>` from a temporary index, 20 MiB per-file cap, fresh-session brief when a resume ends within `resume_min_s`); steer by stop and resume (≤ 3 per run; the spike also tries `--input-format stream-json`); `workspaces` rows for reuse; per-run quota reports when a fixture proves a typed field.
- **Ф5:** `shims` permission (read-only host shims). **Ф6:** `none` permission; remote workers.

## Alternatives
- stdout as a pipe to the faro daemon: a restart kills the agent (F-14).
- Copy native transcripts into the run dir: double storage; the archive keeps the durable copy (decision 6).
- A per-run CLI home: native transcripts die with GC and resume breaks.
- Treat any non-zero exit without `exec.json` as `lost` (step 05): it burns a ladder slot on a daemon outage and leaves the lease charged (G-6).
- GC by the recorded `temp_dir` only (step 05): a dir made before `job.json` could never be reclaimed (G-9).

## Consequences
- A faro restart or crash never kills an agent, and its result is collected from the run dir.
- The raw corpus serves replay tests (NFR-18), debugging and a later normaliser.
- Two spikes (CLI flags, sandbox properties) come first; both have recorded fallbacks.

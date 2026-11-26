# ADR-0004: agent runs — execution, capture, checkpoint, sandbox

- Status: proposed (step 04; step 05: review 0002 X-1, X-3, X-5, X-7, X-18, X-19)
- Date: 2026-11-26
- Inputs: review 0001 F-14, F-24, F-33, F-34, F-35, F-36; decisions 6 and 8 of `plan/04-fix.md`; session-archive analysis `~/second-brain-data/self-hosted-services/shuffler-reset-2026-11/F-session-archive.md`; v1 `checkpoint.py`, `steering.py`, `card_tmp.py`, `docker_guard.py` (read only)
- Related: [ADR-0001](0001-faro-architecture.md) §5–§6, `contracts/job.v1.json`, `run-manifest.v1.json`, `stage-run.v1.json`

## Context
ADR-0001 fixes what a stage run is; this ADR fixes how the worker runs an agent CLI so that a faro restart never kills it, every byte it prints is kept, the CLI's own transcript stays findable, a stopped run can resume, and the agent cannot touch what its permissions do not allow. The CLI flag combinations faro depends on are not all documented (F-24), so the first Ф3 step is a spike with recorded fixtures.

## Decision

### 1. The worker owns the process and the run dir (F-14, F-18)
- `Recover` (every start_job attempt after the first, ADR-0001 §15) reads the run dir, the unit by name and the replayed lease before anything is launched.
- `Prepare` (IO, outside the engine transaction): create or reuse the workspace, create `run_root/runs/<stage_run hex>/` (0700) and the temp dir (§9), assemble the prompt from `roles` bytes at the agent-skills commit, take the hostres lease (ADR-0001 §9), write `job.json`. It reports all of it in `stage_run.started`.
- The transient unit `faro-R<hex>.service` (slice = lease slice) runs `hostres exec -- faro worker exec <run dir>`: the payload starts only after hostres confirms the lease from inside the slice (exit 77 otherwise). `worker exec` starts the CLI, owns it and runs the watchdogs (stall, exit grace, wall budget), so they outlive a faro restart. Every stage kind, deliver included, runs this way. Layout:

| file | written by | rule |
|---|---|---|
| `job.json` | Prepare | the start_job payload plus resolved paths |
| `prompt.md` | Prepare | artifact `prompt` |
| `exec.json` | `worker exec` | pid and start time, written before the first CLI starts: "the payload began" |
| `intent.json` | the stage, before its side effect | ADR-0001 §15 (vault push, Ф4 integrate push, deploy); fsync'd; read by Recover |
| `inv-<n>.stdout`, `inv-<n>.stderr` | the CLI, via `StandardOutput=append:` / pipes owned by `worker exec` | byte for byte, before any decoding; artifacts `cli_stdout`, `cli_stderr`; these files are the NFR-18 replay corpus |
| `result.json` | `worker exec` | the validated stage result (temp + rename, NFR-13) |
| `exit.json` | `worker exec` | per invocation: exit code, terminal-event seen, timestamps, watchdog cause (`stall`, `exit_grace`, `wall`) |
| `manifest.json` | `Collect` | `faro.run-manifest.v1`, rewritten at the terminal state; never deleted |

- `Collect` runs only once the unit is inactive and reads the run dir first, so a run that ended while faro was down is recognised. `lost` = unit inactive, and no terminal event in the last `inv-<n>.stdout`, and no `exit.json` entry for it. Unit `ExecMainStatus=77` with no `exec.json` = confirm denied → `lease_lost`; `Result=timeout` (the `RuntimeMaxSec` backstop) → `budget_exhausted`.

### 2. CLI launch
| CLI | argv core (exact flags live in the adapter and its fixtures) | session id | home |
|---|---|---|---|
| claude | `-p --output-format stream-json --verbose --json-schema <inline wire schema> --session-id <uuid>`; resume `--resume <id>` | assigned by faro before launch | `CLAUDE_CONFIG_DIR` = account `credential_home` |
| codex (Ф4) | `exec --json --output-schema <wire file> -o <run dir>/last.json`; resume `exec resume <id>` | from `thread.started` → `stage_run.session` | `CODEX_HOME` = account home |
| agy (Ф4+) | `--output-format stream-json`, `--json-schema` when its fixtures pass (agy 1.5.18 lists the flag), else file mode | from `init.conversation_id` | its global store (no home flag) |

The prompt goes on stdin. Role files go in project-level dirs inside the workspace (`.claude/skills`, `.agents/skills`), never in the account home. A per-run home that GC deletes is not used: the native transcript must outlive the run dir, and resume needs it.

### 3. Structured output (F-24, decision 8)
- **Spike (first Ф3 step, fixtures committed):** claude `stream-json` + `--json-schema`; `--resume` + `--json-schema`; a run that ends without valid output; a rate-limited run; the `rate_limit_event` shape.
- **Pass:** use stream-json + `--json-schema`; the result is `structured_output` of the terminal `result` event.
- **Fallback (recorded now):** `--output-format json` per invocation, with stdout still saved raw to `inv-<n>.stdout`. The stall watchdog then uses process liveness and output growth instead of stream events.
- A missing `structured_output`, or one that fails the full schema, gets one repair turn by resume with the validator's typed errors (an `invocation` of kind `repair`), then `failed(invalid_output)` (FR-29).
- codex: `--output-schema` with a path; the `turn.failed` and `error` fixtures gate codex routing in Ф4. agy: native mode if its fixtures pass, else file mode (`$FARO_OUT/result.json`). Until a fixture exists, any unknown shape is `protocol_error`.

### 4. Classification and usage
- Only the terminal event's typed fields decide (error type or code, HTTP status, reset time, `is_error`); `result` text, messages and stderr are evidence (FR-30). One table maps them to `failure_class`.
- Usage per invocation: input, output, cache read/write tokens, `reasoning_tokens` (codex), `cost_usd` (null when not reported), and `model_reported` (claude `modelUsage` key, codex `turn_context.model`, agy `init.model`). Without a terminal event the worker sums typed per-message usage from the stream and marks `partial: true`. Invocations are the only usage record: the stage run, stage and task totals are sums over them, and each invocation's stdout/stderr refs are its `cli_stdout`/`cli_stderr` artifact rows (X-19).
- Quota spent per run is stored only when an adapter fixture proves a typed per-run quota field (`invocation.quota_reports`, Ф4); otherwise pool consumption comes from `quota_readings`.

### 5. Session capture (decision 6)
- **Raw streams:** every invocation's stdout and stderr, byte for byte (§1).
- **Native transcript pointer, not a copy:** at Collect the adapter resolves the transcript path from the account home and session id (claude `<home>/projects/<mangled cwd>/<sid>.jsonl`; codex `<home>/sessions/YYYY/MM/DD/rollout-*-<sid>.jsonl`; agy its conversation store) and records `{path, cli_home, sha256, bytes, offset_start, offset_end}`, where the offsets bound what this stage run appended. Not found → null, never a failure.
- **Manifest:** `run-manifest.v1`, about 1 KB, no message text: ids, work type, role, prompt sha, route and CLI home, versions, session, model reported, times, wait, outcome, usage, invocations with file refs, transcript pointer, lease and receipt.
- **Retention:** raw CLI logs ≥ 30 days (`gc.cli_log_retention_days`; the artifact row stays with `retained = false`); manifests never deleted; transcripts in account homes are never touched by faro (NFR-14).
- **Privacy:** run dirs 0700, files 0600; transcripts and raw logs are never served by `/v1`, SSE, HQ or Discord; HQ gets manifest fields and typed results only.
- **Deferred (named here):** the normaliser into a unified session format, analytics over transcripts, and conversation-archive ingestion of faro runs by manifest (automation, Ф4). The raw corpus plus manifests lets each be built later over all history.

### 6. Checkpoint and resume (F-33, Ф4 for writable workspaces)
- A checkpoint is a commit at `refs/faro/checkpoints/<stage_run hex>` built from a temporary index (`GIT_INDEX_FILE`) over staged, unstaged and untracked non-ignored files, with a 20 MiB per-file cap; HEAD, index and origin are untouched. `stage_run.stopped.checkpoint = {ref, sha}`. `workspace` owns it.
- A resume that ends within `resume_min_s` without a terminal event is retried once as a fresh session with a generated brief: commits since base, checkpoint diffstat, last typed result.
- Ф3 workspaces are read-only (`ro-main`, `dir`), so Ф3 resumes the session only and needs no checkpoint.

### 7. Permissions enforcement (F-34)
| token | CLI tool allowlist (per adapter) | unit sandbox |
|---|---|---|
| `ro` | read and search tools; no edit or write tools | `ReadOnlyPaths=` workspace and live checkouts; `ReadWritePaths=` run dir, account home, temp dir |
| `web` | web search and fetch tools | as the base permission |
| `rw` (Ф4) | edit tools in the worktree | `ReadWritePaths=` the worktree as well |
| `shims` (Ф5) | read-only host shims on PATH | as `ro` |
| always | no push, deploy, sudo or docker mutation | `InaccessiblePaths=/run/docker.sock`, hostres `admin.sock` and its token dir; a faro `docker` PATH shim that refuses mutations |

- A read-only stage is checked afterwards: tree and status unchanged, and the live checkouts' HEAD and status unchanged (v1 snapshot compare) → else `permission_violation` (FR-58).
- **Spike (Ф3, read-only):** check which of these properties a user-manager unit accepts (they may need user namespaces). If they are missing, the fallback is the tool allowlist plus the docker shim plus the post-run checks, and `/health` shows `sandbox: degraded`.

### 8. Steer (F-35, Ф4)
A steer is `stop_job(cause=steer)` at a checkpoint, then a resume whose next user turn is the steer text (`job.v1` `steer_texts`). At most 3 per stage run; the next is rejected with `steer_limit`. The F-24 spike also tries `--input-format stream-json`; if it works, steer can become a live turn later without a contract change.

### 9. Temp dirs (F-36)
`TMPDIR=<temp_root>/t<8 hex>`, where `temp_root` is a short on-disk path (not tmpfs, short enough for 108-byte unix socket paths), or the repo contract's `temp_root`. The 8 hex are of `sha256(stage_run id ‖ n)`, never the UUIDv7's leading (time) digits; Prepare creates the dir with an exclusive `mkdir` and on a collision retries with n + 1, writes `.faro-owner` (the full stage-run id, 0600) and reports the actual path as `temp_dir` (X-18). Under inode pressure the worker falls back to `run dir/tmp`. GC removes a temp dir only if its `.faro-owner` names a terminal run whose `temp_dir` is that path; it runs `chmod -R u+w` first, only inside faro's roots (NFR-14).

## Alternatives
- stdout as a pipe to the faro daemon: a restart kills the agent (F-14).
- Copy native transcripts into the run dir: double storage; the archive keeps the durable copy (decision 6).
- Normalise transcripts at run end: three moving formats; silent field loss at the next CLI release.
- A per-run CLI home: native transcripts die with GC and resume breaks (v1 needed a symlink hack).
- Live steer injection into a one-shot CLI: no documented turn boundary.

## Consequences
- A faro restart, crash or self-deploy never kills an agent, and its result is collected from the run dir.
- The raw corpus serves replay tests (NFR-18), debugging and a later normaliser from the same files.
- Two spikes (CLI flags, sandbox properties) come before the runner is built; both have recorded fallbacks.

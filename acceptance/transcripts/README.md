# Transcript store acceptance (task 60599)

Run `CGO_ENABLED=0 go test -count=1 ./acceptance/transcripts` on Linux or macOS.
The code author leaves this suite and the tests it names intact.

| Criterion | Test | Pinned behavior |
|---|---|---|
| AC-1 | `store_test.go` | `transcripts.New(dir)` makes `dir` (0700) on first write. `Move(src, sha256, bytes)` stores the first `bytes` bytes of `src` as `<dir>/<sha256[:2]>/<sha256>.zst` (a zstd frame, 0600, in 0700 dirs) and removes `src`. `Copy` stores the same object and leaves `src`. `Path(sha256)` names that object; both return it. |
| AC-1 | `store_test.go` | Bytes that do not hash to the digest are `ErrDigest`. A link in a file's place is refused. Neither writes an object or touches the source. A second move of known bytes keeps the object unchanged and removes its source. |
| AC-2 | `store_test.go` | `transcripts.Read(path, sha256, bytes)` reads a `.zst` object or a raw file. It returns the first `bytes` bytes only when they hash to the digest, else `ErrDigest`. A missing file is `fs.ErrNotExist`. |
| AC-1 | step9 `transcript_store_test.go`, codex `transcript_store_test.go` | A worker given `Dependencies.Transcripts` stores the run's transcripts at collection. The end report's `transcript` points at the object with the uncompressed digest, size and offsets. A native file under `<run dir>/cli` is moved; a Codex rollout under the account's `CODEX_HOME` is copied and left. Each invocation's `inv-<n>.stdout` moves to the object of its recorded digest; `inv-<n>.stderr` stays. |
| AC-1, AC-3 | daemon `TestGCKeepsEveryTranscript` and the GC tests beside it | GC past `cli_log_retention_days` removes a recorded invocation's `inv-<n>.stderr` only. It never removes a stdout, a native transcript or a store object. `cli_logs_removed` counts stderr files. |
| AC-2, AC-3 | daemon `TestMigrateTranscriptsMovesEndedRunsIntoTheStore`, `TestMigrateTranscriptsLeavesAFileThatNoLongerMatches` | `faro maintenance migrate-transcripts [--wait-s N]` queues `run_maintenance` kind `migrate_transcripts`. Every ended run's recorded transcript and stdout go into the store: moved from the run dir, copied from elsewhere. A run's `transcript.path` becomes its object, other fields unchanged. |
| AC-2, AC-3 | same | The result counts `migrated`, `already_in_store`, `missing`, `failed` and `bytes_before`, `bytes_after`, `bytes_saved`. A second run migrates nothing. A file failing its digest stays, unchanged, counted `failed` and logged by path; the command then fails `unavailable` with its result. |
| AC-2 | daemon `TestMigrateTranscriptsMovesEndedRunsIntoTheStore`, `TestStageRunTranscriptRefusals` | `faro transcript show <id> --native [--inv N]` prints the run's transcript, or invocation N's stdout, read on this host from the store or the raw file. With none, or an unknown run, it exits 1 `not_found`; bytes failing their digest exit 1. Neither prints anything. A malformed line (or the deleted `faro stage-run transcript`) exits 2. |
| AC-1, AC-2 | `store_test.go`, `normalize_test.go` | `Store.Put(data)` stores bytes as a zstd object named by their sha256 and is idempotent on repeat. `Store.ReadKept(path, sha, bytes)` reads a raw file or falls back to its store object. `transcripts.Normalizer` exposes `Version()` and `Normalize([]byte) contract.TranscriptStream`. |
| AC-2, AC-3 | daemon `TestNormalizeTranscriptsAdaptersAndCounts`, `TestNormalizeTranscriptsMissingAndFailed` | `faro maintenance normalize-transcripts` normalizes ended runs for registered CLIs (`subscription`, `codex`, `agy`) into canonical `faro.transcript.v1` objects, leaves unregistered CLIs native-only, skips already-current runs, re-normalizes after a normalizer version bump, counts `missing` on missing/mismatched stdout, and fails `unavailable` with its result when storing or recording fails. |
| AC-3 | daemon `TestTranscriptShowPagingJSONNativeAndRefusals`, `TestBackupIncludesNormalizedIndexAndStoreIsDurable` | `faro transcript show <id> [--page N] [--json] [--native [--inv N]]` prints paged normalized messages (50 per page, tool parts cut to 200 runes, footer `page N/M`), whole `faro.transcript.v1` JSON with `--json`, or raw bytes with `--native`; an unnormalized run exits 1 `not_found` naming `--native`. Nightly backup copies the normalized index columns and GC keeps normalized objects. |
| AC-3 | step12 `TestInsightModels`, `TestCLIInsightsModels` | `GET /v1/insights/models` and `faro insights models --from --to` aggregate ended agent runs by `model × stage × tier` with runs, first-pass counts/ratios, landed and rounds-to-land, exact token/cost usage, and wall-time p50/p90, excluding CLI-less runs. |

## Defaults for underspecified interfaces

- The store is `server.transcripts_dir`, absent `<state_dir>/transcripts`, resolved at load like `cache_root`.
  The daemon suite uses the default.
- A worker without `Dependencies.Transcripts` leaves transcripts where the run wrote them.
  Every other worker suite composes no store; `faro serve` always composes one.
- An object is named by the sha256 of its uncompressed bytes.
  An invocation's stdout object follows from its recorded `stdout_sha256`, so no column changes.
- A recorded file is copied when it lies outside its run dir, else moved.
- `faro transcript show` reads `FARO_CONFIG` for `run_root` and the store, like the other local commands, and replaces `faro stage-run transcript`.

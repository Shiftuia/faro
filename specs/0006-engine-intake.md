# Spec 0006: Engine Write Loop, Dispatch, Write API, and Intake (`0006-engine-intake`)

- **Phase / Step:** Ф3 step 6 (`docs/ARCHITECTURE.md §8` row 6)
- **References:** [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md) §1, §3–§4, §8; [docs/SPEC.md](../docs/SPEC.md) (FR-1–FR-3, FR-12, FR-19, FR-23, FR-25, FR-26, FR-34, FR-66, FR-76, FR-105, FR-107; NFR-9, NFR-19); [docs/status.md](../docs/status.md) Next items 1–2; `acceptance/step6/README.md`
- **Kill metric / date:** 100% pass of `acceptance/step6` and `make check` across 3 consecutive runs after `go clean -testcache` by 2026-12-05.

## Scope
Implement the `engine` write loop, the `dispatch` pass, the four `/v1` write endpoints (`api`), and the two step-5 leftovers, without modifying `acceptance/`. Not in scope: a `cmd/faro` process, Unix-socket peer auth, applying configuration, seeding the first scheduled maintenance, and the `stage_run.lease_observed`, `alert.*`, `config.applied` and `hostres.event_imported` inputs.

## Key Decisions
| area | decision |
|---|---|
| transactions | `store.WriteTx` runs one `BEGIN IMMEDIATE` transaction on one connection. Every engine input reads its facts, calls the `afterRead` observer, and applies inside that transaction. The engine runs its write transactions one at a time, so its own writers never meet `SQLITE_BUSY` (D-127). |
| clock | The scheduler and the dispatch claim sample the clock inside their own write transaction and never carry a sample across transactions (D-127). |
| write queries | `db/queries/write.sql`; `DispatchableCommands` also returns `created_at`, `not_before`, `caused_by_event` so a pass can build the whole `command.v1` record. Schema unchanged. |
| scheduler | One decision per transaction. The idle transaction also reads `NextDeadline(now)`. A decision the owning aggregate rejects rolls back and returns an error (no spin). |
| snapshot | Built from the same aggregate loader the writer uses; a waiting retry's route comes from `core/task.RetryRoute`. |
| internal inputs | `Submit` accepts `stage_run.started`, `stage_run.ended` and `command.finished` (D-126). A schema failure or unknown kind appends only `event.rejected(schema_invalid)`. A successful maintenance report must name the stored command's maintenance kind. Original strings are checked for UTF-8 before the first marshal: a bad result body settles as `invalid_output`, bad text elsewhere is `schema_invalid`. A rejected report is neither a maintenance success nor a timeline fact (D-127). |
| write API | Authenticate bearer digest, check the permission, decode strictly, then run the replay lookup inside the writer transaction. Intake hashes the RFC 8785 form of the caller's bytes. Current declarations are those of the latest `config.applied`. |
| startup | `store.CheckStartup` (now also resolving each queued task's pinned execute role), then one requeue transaction. |
| roles | Every git call carries `--no-replace-objects`. |

## Acceptance Criteria
`AC-1`–`AC-9` and the step 6d regressions (review 0027 findings 1–4 and 6) are defined in [`acceptance/step6/README.md`](../acceptance/step6/README.md).

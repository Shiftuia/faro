# agent.run acceptance

`agent-run-work-type`: a client service runs one agent turn as an `agent.run` task and reads its schema-checked
result over `/v1`. Run `go test -short ./acceptance/agentrun`.

## Assumed API

- Contracts as committed: `task-spec.v1` `inputs` (`common.v1` `task_input`) and `result_schema`; `work-type.v2`
  `intake.client_result` and `ends_on_failure`; `job.v1` `agent_spec.result.output_schema` and
  `agent_spec.task.inputs`; `config.v1` `limits.client_failure_alert_after`; alert kind `client_failures`;
  `api-read.v1` `task_result`; error code `result_schema_invalid`; the shipped `config/work-types/agent.run.json`
  and `faro/result.agent-run.v1`.
- `api.NewWriteHandler(e, cfg)` takes `POST /v1/tasks` as JSON or `multipart/form-data` (the `spec` part, then one
  `input` part per manifest entry) and stores a created task's files under `cfg.Server.RunRoot/inputs/<task hex>/`.
  A client with `submit` may cancel a task its own actor submitted.
- `api.NewReadHandlerWith` serves `GET /v1/tasks/{id}/result`, decoded by `decode.DecodeReadAnswer` as
  `faro/api-read.v1#/$defs/task_result`, which `decode.Decoders` registers.
- The fixture applies `agent.run` and `research` through `engine.ApplyConfig` on the fake broker and drives runs by
  the writer's reports, as step6 does; the worker's own output check is step10's.

## Acceptance

| Criterion | Tests |
|---|---|
| AC-1 | `openspec/specs/work-types-and-roles/spec.md` (The agent.run work type, with its API and failure semantics in `api-and-observability` and `task-lifecycle`); declaration: `TestAgentRunDeclaresOneExecuteStageWithoutDelivery`, `TestEndsOnFailureNeedsAFailedEndAndNoWait`, `TestShippedTypesNotifyOnEnd` (agent.run alone is quiet) |
| AC-2 | `TestAgentRunIntakeStoresInputFilesOnDisk`, `TestAgentRunIntakeStreamsInputs`, `TestAgentRunJobCarriesTheClientSchemaAndInputs`, `TestAgentRunSucceedsWithTheValidatedOutput`, `TestTheResultReadDerivesStatusFromStateAndOutcome`, `TestAgentRunDeclinedIsFinal`; step10: `TestAgentRunInputsAreFilesTheTurnReads`; daemon: `TestGCRemovesAClosedTasksInputFiles` |
| AC-3 | `TestAgentRunIntakeRefusesAMissingOrUnfitResultSchema`, `TestOtherWorkTypesRefuseInputsAndResultSchema`, `TestAgentRunIntakeBoundsInputs`, `TestAgentRunIntakeRefusesPartsThatDisagreeWithTheManifest`, `TestOutputBreakingTheClientSchemaEndsTheTaskFailed`, `TestAgentRunAuthFailureStillOpensTheFailureGate`, `TestAgentRunLimitWithNoRouteLeftIsAWait`, `TestAgentRunWithoutCapacityIsAWait`, `TestAgentRunResubmitWithTheSameKeyIsIdempotent`, `TestCancelEndsAQueuedOrRunningAgentRun`, `TestAClientsFailureStreakRaisesOneAlert`; step10: `TestAgentRunOutputIsCheckedAgainstTheClientSchema` |
| AC-4 | step1: `TestOpenAPIRefsResolve` (20 operations), `TestOpenAPIDocumentsTheClientFlow` |

Bounds: at most 100 files, each at most 20 MiB, 25 MiB together; the schema at most 64 KiB in RFC 8785 form.
`TestAgentRunIntakeStreamsInputs` sends 24 MiB from readers never held whole and requires intake to allocate less
than that (`runtime.MemStats.TotalAlloc`), so neither the body nor a file may be buffered. The streak test sets the
threshold to 3; the other fixtures set 5, the default, since a config decoded from an example leaves it 0.

The deploy fixtures (`acceptance/deploy/testdata`) bind `[roles.agent-run]` to `agent.run`, as the host config must
before a build shipping it starts.

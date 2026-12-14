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

## Task 6786

- `TestTheResultReadRefusesATaskWithoutAClientResult`: `GET /v1/tasks/{id}/result` of a research task, queued or
  cancelled, by id or seq, is `409 no_client_result` (a new `api-write.v1` `error_code`); an `agent.run` task still
  answers.
- step10 `TestAgentRunDeclinedIsPresentExactlyWhenDeclined`: the worker refuses a declined result without `declined`,
  or a done one with it, as `invalid_output` at `/declined`.
- daemon `TestGCSweepsStagingDirsOlderThanTheSafetyWindow`: GC on a fixed clock removes `<run_root>/inputs/.staging-*`
  dirs last changed more than an hour ago and keeps younger ones and task input dirs.

## Task 14382

- `role_bridge.image` (optional; since task 25813 a `role.yaml` key): an execute run in the role starts the named
  `[images.<key>]` row's ref in place of its stage's declared image; isolation stays the stage's. Absent: the declared image.
- `TestAgentRunInARoleWithAnImageLaunchesOnThatImage`: a `designer` role with `image = "video"` gets the video
  row's ref as `agent_spec.image`, still `ro`, workspace `dir`, no `dev` block; `agent-run` and `critic` keep `agent`.
- `TestARoleAskingForRwOutsideRwAllowedIsRefused`: intake refuses a role naming no configured image row, naming it.

## Task 25813

Roles come from agent-skills through the `engine.Roles` port (`acceptance/internal/skillstest` fakes it; API in step5's README):
`TestAPushedRoleChangeIsUsedByTheNextStageWithoutARestart`, `TestANewReadOnlyRoleNeedsNoConfigChange`,
`TestARoleAskingForRwOutsideRwAllowedIsRefused`, `TestARoleRemovedFromMainLeavesOtherWorkScheduling`.

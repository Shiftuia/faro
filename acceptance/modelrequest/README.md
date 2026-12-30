# Model request acceptance

Task 75832: a client chooses the model an `agent.run` task runs on; routing honours it or says why not. Run
`go test -short ./acceptance/modelrequest`.

## Assumed API

- Contracts as committed: `common.v1` `model_request` {`id`, `effort`?} and `route.requested_model`; `task-spec.v1`
  `model`; `work-type.v2` `stage_agent.model_override`; `model-catalog.v1` `catalog_model.family` and `label`;
  `api-read.v1` `model_list`, `wait.model` and wait kind `model_unroutable`; `api-write.v1` error codes
  `unknown_model` and `model_unroutable` (422); `api.v1.yaml` `GET /v1/models` (listModels).
- The shipped `config/work-types/agent.run.json` is v4, its execute stage setting `model_override`; no other shipped
  stage sets it.
- `engine.Engine.Reload(ctx, cfg, models pricing.Catalog, revision, types)` makes the configuration and the model
  catalog in force together; `engine.Engine.Catalog()` serves the catalog in force. The fixture hands the catalog
  over with a Reload right after `ApplyConfig`; how serve hands it over at start is the implementer's.
- `api.NewReadHandlerWith(db, cfg, api.ReadDeps{Config: e.Config, Catalog: e.Catalog})` serves `GET /v1/models`,
  decoded by `decode.Decode` as `faro/api-read.v1#/$defs/model_list`, which `decode.Decoders` registers.
- `GET /v1/stage-runs/{id}` serves `route.requested_model` (stored as `stage_runs.requested_model`).

The fixture's routing: `agent.run`'s row holds `subscription/opus/high` then `agy/gemini-3.1-pro-high/none`; the
`*/*/*` row `subscription/sonnet/medium`, `codex/gpt-5-codex/high` (its account disabled), `agy/gemini-3-pro/none` and
`opencode/gpt-oss-120b-medium` under `data_use = "retains"`. Each CLI spelling is a catalog alias. The `critic` role's
default model is Haiku, which no routing candidate serves.

## Acceptance

| Criterion | Tests |
|---|---|
| AC-1 | `TestAModelRequestIsStoredWithTheTask`, `TestAnUnknownModelIsRefusedNamingTheChoosableIDs`, `TestAWorkTypeWithoutModelOverrideRefusesAModel`, `TestAMalformedModelRequestIsSchemaInvalid`, `TestReleaseRechecksTheModelRequest`, `TestATaskWithoutAModelRoutesAsBefore`; declaration: `TestOnlyAgentRunLetsATaskRequestItsModel`; the unchanged step4, opencode and agy routing suites |
| AC-2 | `TestAModelNoEnabledAccountCanServeIsRefused`, `TestARequestedModelRunsOnTheCandidateServingIt`, `TestARequestReachesOtherRowsAndSetsTheEffort`, `TestARequestReplacesTheRoleDefault`, `TestABusyAccountIsAWaitForTheModelNeverASwap`, `TestASwitchedOffAccountIsAWaitForTheModel`, `TestAModelLostOnReloadWaitsUntilItIsRoutable`, `TestALimitFailsOverOnlyInsideTheRequestedModel` |
| AC-3 | `TestTheModelsReadListsTheChoosableModels`, `TestTheModelsReadFollowsReloads`, `TestTheModelsReadNeedsReadAndNoParameters`, `TestTheModelsReadWithShippedCatalogShowsClaude56Labels`; usage: `TestLoadModelCatalogReadsTOMLStrictly` (family and label required); step1's example and OpenAPI suites |

Status: every refusal of this class is 422 (the `x-faro-http-status` table owns codes), so AC-1's "400" reads as
"a client error".

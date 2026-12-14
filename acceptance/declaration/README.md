# Declaration v2 acceptance

## Assumed API

- `contracts/work-type.v2.json` is generated into `contract.WorkType` with
  `Intake.Repos []contract.RepoCount` and `contract.WorkTypeStage{ID, Kind,
  Capacity, RepoLease *StageRepoLease, InputFrom, Agent *StageAgent, Deliver
  *StageDeliver}`; `StageAgent{Role, RoleOverride, Permissions, Workspace,
  Image, ResultSchema, Guidance, Params}`; `StageDeliver{Target, Params}`.
  The decoder key is `faro/work-type.v2`.
- `job.v1`: `Job.Capacity contract.JobCapacity{Key, CPUTokens, MemMiB}`,
  `AgentSpec.Image`, `AgentSpec.Guidance`, `AgentSpecInputs.StageResult
  *contract.StageResult`. `config.v1`: `Config.Capacity` (`CapacityRow`) and
  `Config.Images` (`ImageRow{Ref}`).
- `worktype.Load` and `graph.Graph.Stage` as today; a not-yet-built need fails
  the load with an error holding the stage id and `not yet`.
- `config.Load` refuses a declared capacity or image key without a row, an
  image `ref` not `<name>@sha256:<64 hex>`, and a stage permission outside its
  role's ceiling, naming the key, ref, or stage and permission.
- `broker.Request.Capacity contract.JobCapacity` replaces `Profile`.
- `worker.Instructions` returns the role text only; the prompt takes
  `job.Spec.Agent.Guidance`. `worker.Deliverer` gains `CheckStage(params
  contract.StageDeliverParams, sources []contract.OutputContract) error`.
- worker/prepare exports `Pins`, `RepoRemote`, `IndependentCheckout`,
  `RepoCheckout`, `ReadRepoContract` and `CheckParams`.
- `podman.Settings` has no `Image`; a run launches its job's image.
- `cmd/faro`: `checkStageNeeds(cfg, types, deliverers) error`.
- `resultschema.Parse` refuses an `anyOf` node holding any keyword but
  `anyOf`, `description` and `title`, naming the file, `anyOf`, the keyword
  and the node's JSON pointer.

## Acceptance

- The shipped research v6 declares each stage's needs as data.
- Each stage-need loader rule refuses its breaker, naming the stage or alias;
  a lease of the task's primary repo on an agent stage loads.
- An agent stage's `rw`, `rw-main` and image key `repo-toolchain` load
  only together, `rw-main` in slot `one` with the other slots null (E3); a
  refusal names the stage.
- A shipped declaration keeps the bundle digest released under its name and version (`testdata/released.json`); a changed one takes a new version. Frozen result schemas (task 3051, `released_schemas_test.go`): every result schema faro ships, its own (`contract.KnownResultSchemas`, bytes from `contracts.Faro`) and every one a shipped declaration names, is recorded in `testdata/released-schemas.json` with the digest the database registers, and keeps it, descriptions included; a change takes a new id. The record replaces a release tag, which faro's check clone lacks. The shipped research and dev.repo-lite declare `notify_on_end: true` (`WorkType.NotifyOnEnd`, `notify_test.go`).

The other tests of this change live beside the harness they reuse: step3
(start jobs, `input_from`, a lease on an agent stage), step4 (the queue
wait), step5 (config keys and the ceiling), step7 (the hostres request),
step8 (guidance), step10 (intake ceiling, the job's image), results (K-144),
`adapters/vault` and `cmd/faro` (startup stage check).

Preview work types (C5) assume `WorkType.Status` (default `active`),
`WorkType.Gaps` and `WorkTypeStage.Check *StageCheck{Image, Params}`, with
`StageKindCheck`, `StageOutcomePassed` and `StageOutcomeFailed`.
`worktype.Load` refuses an active declaration naming a gap with an error
holding the type and its first gap. It loads a preview. The shipped files sit under
`acceptance/internal/shipped`: `WorkTypes` and `Schemas` hold research
alone, `AllWorkTypes` and `AllSchemas` every shipped file. The other C5
tests are in step5 (config), daemon (health, UI, intake, image probe),
step10 (`--pull=never`) and boundary (vocabulary).

The check stage (E5): `worktype.Load` loads an active check stage whose input stages are `rw-main` execute stages and refuses any other input, naming the check stage. Its other tests are in step10 (`check_test.go`). With E6 (`local-branch-delivery`) the shipped `dev.repo-lite` is active with no gap (v6 since `task-end-notifications`); the preview tests take `shipped.DevPreview`, a copy naming the gap `later`, and config fixtures without dev bindings take `shipped.PreviewWorkTypesDir`.

dev-repo-min (`bounded_test.go`) assumes the generated `Edge.MaxTraversals *int` and `Edge.Exhausted *EdgeExhausted{Gate, End}` and `StageAgent.ProtectOutputsOf []Key`: the loader refuses a cycle left once bounded edges are removed, naming a stage on it, a bound on an edge to a gate or an end, a bound and `exhausted` apart, `exhausted` other than one listed failure gate or one end among `terminal_outcomes`, `protect_outputs_of` off an `rw-main` agent stage or naming anything but other `rw-main` execute stages (the refusal names the declaring stage), and `StageAgent.WritesProtectedPaths bool` off an `rw-main` stage some `protect_outputs_of` names. A cycle refusal never names a stage that only follows the cycle (`renameStage` makes `deliver` sort first as `archive`). The shipped `dev.repo` (v2 since test-return) and `result.review.v1` load active; `dev.repo-lite` v7 bounds its check loop; v6 and research v6 join `testdata/released.json`; every shipped type notifies on end. Test-return (task 1679, `test_return_test.go`): the shipped `dev.repo` is v2 (`bounded_test.go`), its writers on `faro/result.tests.v1` and `faro/result.implement.v1`, `write_tests` reading `implement` too, and `implement.test_wrong` → `write_tests` bounded once to a failure gate, the one edge with `test_return: true` (`Edge.TestReturn`). The loader refuses, naming `test_return`, the marker on any other edge or a second one, a return to a stage its `from` does not protect, and a target without a `test_right` edge back to `from`; `test_wrong` and `test_right` edges without the marker load. Integrate (task 2260, `integrate_test.go`): the shipped `dev.repo` is v3 (`bounded_test.go`) and v2 joins `testdata/released.json`; the loader refuses, naming the stage, an integrate stage without a `task_primary` lease, reading anything but check stages or nothing, carrying another kind's sub-object or lacking its own, the `integrate` sub-object on another kind, and a read-only stage reading integrate. Run `go test -short ./acceptance/declaration`. No-tests (task 2439): the shipped `dev.repo` is v4 (`bounded_test.go`), `write_tests` on `faro/result.tests.v2` with `no_tests` → `implement`, unbounded; v3 joins `testdata/released.json`. Found items (task 3791): the shipped `dev.repo` is v5 on `result.tests.v3`, `result.implement.v2` and `result.review.v2`, `dev.repo-lite` v8 on `result.dev.v2` (`preview_test.go`); the four join `testdata/released-schemas.json`. Rerun (task 4555): the shipped `dev.repo` is v6 (`bounded_test.go`), `implement` on `faro/result.implement.v3` (`result.implement.v2` plus the outcome `rerun`) with `implement.rerun` → `integrate`, unbounded; v5 joins `testdata/released.json`; `faro/result.implement.v3` and `faro/result.integrate.v2` (replacing the frozen `faro/result.integrate.v1` in `contracts/` as `delivery.v2` replaced v1) join `testdata/released-schemas.json`. Test-wrong list (task 5844): the shipped `dev.repo` is v7 (`bounded_test.go`), `implement` on `faro/result.implement.v4`; v6 joins `testdata/released.json` and `faro/result.implement.v4` joins `testdata/released-schemas.json`. Declared outcome rules (`outcome_rules_test.go`, declared-stage-outcomes): the shipped `dev.repo` is v8, `dev.repo-lite` v9, `research` v7 and `agent.run` v2, each execute stage's `Agent.Outcomes` (`contract.OutcomeRule`) holding today's rules; `dev.repo` v7, `dev.repo-lite` v8 and `agent.run` v1 join `testdata/released.json`. `worktype.Load` refuses a rule naming what the declaration lacks, a tree policy off `rw-main` and `protected_edit = "return"` off the `test_return` source, naming the stage, and loads a declaration without rules. dev.repo v9 (task 8794): the shipped `dev.repo` is v9 (`bounded_test.go`): implement on `faro/result.implement.v5` (joins `testdata/released-schemas.json`) protecting nothing, `recheck` → `check` bounded once, every bound ending (`test_return_exhausted`, `check_exhausted`, `review_exhausted`, `conflict_exhausted`, `integrate_failed`), `ends_on_failure` `budget_exhausted` and `failed` among the terminal outcomes; `writes_protected_paths` loads on the `test_return` target as well as on a protected stage. Loader rules that need v8's protection (`protect_outputs_of`, the test return's refusals) start from `releasedDoc(t, "dev.repo", 8)`; `loadNamed` takes a schema only a released declaration still names from `acceptance/internal/shipped/released/schemas`. dev.repo v10 (task 9767): the shipped `dev.repo` is v10 (`bounded_test.go`), integrate's `conflict` bounded twice; v9 is frozen as `acceptance/internal/shipped/released/dev.repo.v9.json`. dev.repo v11 (task 9877): the shipped `dev.repo` is v11 with implement on `faro/result.implement.v6` (in `testdata/released-schemas.json`); v10 is frozen as `acceptance/internal/shipped/released/dev.repo.v10.json` with `acceptance/internal/shipped/released/schemas/result.implement.v5.json`, and its bundle digest is in `testdata/released.json` (`TestAFrozenDeclarationKeepsItsReleasedDigest`). Protected handoff (task 20166, `protected_return_test.go`): the shipped `dev.repo` is v12 (`bounded_test.go`): `write_tests` reads `integrate` too, implement's `done` declares `protected_edit = "return"`, write_tests' `done` is `any` right after implement's `protected_edit`, and `implement.protected_edit` and `integrate.conflict_protected` go to `write_tests` bounded twice to the failure gate, the two edges with `protected_return: true` (`Edge.ProtectedReturn`); v11 is frozen as `acceptance/internal/shipped/released/dev.repo.v11.json` with its digest in `testdata/released.json`, and `faro/result.integrate.v3` (replacing `faro/result.integrate.v2` in `contracts/`) and `faro/result.protected-edit.v1` join `testdata/released-schemas.json`. The loader tests start from v11 with the handoff added by hand (`handoffDoc`): it loads; a return rule without a `protected_return` edge (v8's return on its `test_return` edge alone included), an edge on `protected_edit` without a return rule, either handoff unmarked, the marker on any other edge, a handoff to a stage without `writes_protected_paths` or straight to a failure gate, and a return rule on the read-only review are refused, naming the stage and outcome or `protected_return`; both handoffs pointed at a decision gate load. v11 loads with no route for either outcome. The frozen v8 copy declares no `protected_edit` return (its protected test return is retired). dev.repo v13 (task 17744, `design_test.go`): `contract.WorkType.EntryByTier` (`entry_by_tier`, tier → stage) and `WorkTypeStage.ContextFrom` (`context_from`) are generated; `graph.Graph.EntryFor(contract.Tier)` is the tier's entry, else `entry`. The shipped `dev.repo` is v13, v12 with the design: entry `write_tests`, M and L entering at `design` (architect, `ro`, `ro-main`, image and capacity `agent`, `faro/result.design.v1`, input `review`, context its own earlier note), `write_tests`, `implement` and `review` listing `design` in `context_from`, review on `faro/result.review.v3` whose `redesign` returns to design bounded once, then a failure gate. The loader refuses an `entry_by_tier` stage the declaration lacks (naming it and `entry_by_tier`), a tier outside S, M and L, a stage no entry reaches (naming it), and `context_from` off an execute stage or naming anything but its execute stages, or one twice (naming the declaring stage and `context_from`). v12 is frozen as `acceptance/internal/shipped/released/dev.repo.v12.json` with its digest in `testdata/released.json`; `faro/result.design.v1` and `faro/result.review.v3` join `testdata/released-schemas.json`.

# Result schemas acceptance

## Assumed API

- `resultschema.Parse(file string, raw []byte) (*resultschema.Schema, error)`
  loads `work_types_dir/schemas/<file>`. It refuses, naming the file and the
  keyword, a schema outside the agent profile or the root rules. It refuses a
  `$id` other than `faro/` + file minus `.json`, naming the id, and it refuses
  a repeated member.
- `(*Schema).ID() contract.OutputContract`, `SHA256() contract.SHA256` (of the
  RFC 8785 form of the bytes), `JSON() []byte` (the bytes as read),
  `RoutingKeys() []contract.StageOutcome` (the `status` enum, in order) and
  `Wire() []byte` (the derived agent-facing copy).
- `(*Schema).Validate(body []byte, decisionAutoDefault bool)
  []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem` checks the
  schema, the agent text rule and the envelope question rules. It returns nil
  when the body fits, and otherwise `{path, keyword}` with JSON-pointer paths.
- `worktype.Load(files)` takes `schemas/<file>` keys as result schemas.
  `worktype.Declaration.Schemas []*resultschema.Schema` lists the schemas a
  declaration names. `Ref.SHA256` is the bundle hash.
- `graph.New(decl, []graph.Result)` and `(*graph.Graph).Result(stage)
  (graph.Result, bool)`, where `graph.Result` is `{ID contract.OutputContract,
  SHA256 contract.SHA256, Schema string, Wire string, RoutingKeys
  []contract.StageOutcome, Question bool}`. `delivery.v2` stays built in.
- `engine.WorkTypeBody.Schemas []*resultschema.Schema` is registered by
  `ApplyConfig`.
- `job.Spec.Agent.Result` (`contract.AgentSpecResult{ID, SHA256, Schema,
  Wire}`) replaces `OutputContract`. `worker.Dependencies.Rules` goes.

## Acceptance

- Each refused keyword and root rule fails the load, naming the file.
- Research's derived wire equals `testdata/result.research.v2.wire.json`. That
  file is the wire copy generated for research v1 before C3, with
  only the root description changed.
- The agent text rule holds on `testdata/second`, a work type no Go code names.
- It holds on every string a body holds, member names included, even where no
  schema node describes it (an array without `items`); research results fit.
- `x-faro-text` on a node whose `type` is not `string` fails the load, naming
  the file and the node's escaped JSON pointer.
- An `anyOf` fails the load, naming the file, `anyOf` and the pointer, unless
  its node has no `type` or rule of its own and its branches each name one
  distinct JSON type (integer and number count as one) without a nested `anyOf`.
- A member named `question` gets the envelope's text rules only where the
  schema declares the question; anywhere else its strings get the baseline.
- One body yields its violations in one order on every run.
- An unknown, misnamed, unnamed or unloadable schema fails the load.
- An execute stage's outcomes come from its schema.
- The bundle hash covers the schemas.
- A second schema registers as data, origin `declaration`.

Run `go test -short ./acceptance/results`. Before the code lands the package
does not build, because `resultschema` is missing.

test-return (task 1679, `test_return_test.go`): the shipped `result.implement.v1` and `result.tests.v1` parse with their status enums, require their nullable payload member and check its shape and text rule; a fixture schema with members named after its own outcomes validates by its keywords alone (the payload presence rule is core's, for a declaration with the test return).

no-tests (task 2439, `no_tests_test.go`): `result.tests.v1` is replaced in the shipped dir by `result.tests.v2`, whose status enum adds `no_tests` and whose required nullable `no_tests` holds `reasons`, one to twenty agent text blocks of 1 to 2000 characters; `test_return_test.go` checks v2's test-return shape.

found (task 3791, `found_test.go`): `result.tests.v3`, `result.implement.v2`, `result.review.v2` and `result.dev.v2` are their predecessors (now only in `step3`/`step6` testdata) plus the required `found`: at most 20 items `{title (line, 1..200), brief (block, 1..8000), tier S|M|L, kind defect|debt|spec-gap, repo (key)}`; the status enums are unchanged. Rerun (task 4555, `rerun_test.go`): `result.implement.v2` is replaced in the shipped dir by `result.implement.v3` (now in `step3` testdata), whose status enum adds `rerun` and whose required nullable `rerun` holds `failed` (block, 1..4000), `reran` (block, 1..4000) and `results` (block, 1..16000). Test-wrong list (task 5844, `test_return_test.go`): `result.implement.v3` is replaced in the shipped dir by `result.implement.v4`, whose `test_wrong` is `{tests: 1..50 of {test (line, 1..500), reason (block, 1..4000)}, evidence (block, 1..32000)}`; v3's single `{test, reason, evidence}` no longer fits. `recheck_test.go` (task 8794): `faro/result.implement.v5` is v4 with the outcome `recheck` and the required nullable member `recheck: {tests (1..20 lines of 1..500), evidence (1..16000)}`; `parseShipped` falls back to the released copy of a schema no shipped declaration names (`result.implement.v4`). Failing-test evidence (task 9877, `failing_test_evidence_test.go`): `faro/result.implement.v6` is v5 with only its `$id` and descriptions changed, and a `rerun` or `recheck` naming the failing tests and why the failure is not the change's, with no full run, fits it. Design (task 17744, `design_test.go`): `faro/result.design.v1` is `done | blocked` with the envelope question, `summary`, `found` and the required nullable `design_md` (block, 1..12000); `faro/result.review.v3` is `result.review.v2` (now kept under `acceptance/internal/shipped/released/schemas`) with the outcome `redesign`. Both carry `found` (`found_test.go`).

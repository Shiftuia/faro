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
  []contract.StageOutcome, Question bool}`. `delivery.v1` stays built in.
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
- An unknown, misnamed, unnamed or unloadable schema fails the load.
- An execute stage's outcomes come from its schema.
- The bundle hash covers the schemas.
- A second schema registers as data, origin `declaration`.

Run `go test -short ./acceptance/results`. Before the code lands the package
does not build, because `resultschema` is missing.

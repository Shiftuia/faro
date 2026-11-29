# 0004 Two schema profiles, generated models and exact numbers

## Context
One agent-subset profile would lose per-kind `if/then` fail-closed validation; `oneOf` breaks the CLIs and `go-jsonschema`. Mapping hostres `$id`s to `contractv1` pulled `jsonschema/v6`, `os`, `net` and `regexp` into the core. `float64` rounds `2^53+1` and rejects the schema-valid `1e400`. Hand-written validators drifted from their schemas.

## Decision
Records, events and the API use full draft 2020-12; agent outputs use the Claude and OpenAI structured-output intersection with generated, stripped wire copies. Unions are tagged nullable objects. Go models are generated with `go-jsonschema` into a validator-free `contract` package whose hostres types come from the `contractv1/types` leaf; `contract/decode` validates with `jsonschema/v6` and a refusing regexp engine. Every schema `number` is the exact `contract.Decimal` string type. Generated code is committed and checked for drift.

## Consequences
Validation rules live only in schemas and generated tables; a rule that needs Go is listed in `x-faro-semantic-rules`. Costs and other decimals are summed exactly in Go.

## Status
Active

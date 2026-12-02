# 0004 Two schema profiles and exact numbers

## Context
Agent structured output accepts a narrower schema vocabulary than records need, and binary floats lose valid schema numbers such as `2^53+1` and `1e400`.

## Decision
Records, events and the API use full draft 2020-12 with per-kind `if/then`; agent outputs use the Claude and OpenAI structured-output intersection through generated wire copies. Unions are tagged nullable objects. Models are generated into a validator-free `contract` package, and every schema `number` is the exact `contract.Decimal`.

## Why not the alternative
One permissive profile weakens record validation; `oneOf` breaks the CLIs and the generator; `float64` loses information; hand-written validators drift from their schemas.

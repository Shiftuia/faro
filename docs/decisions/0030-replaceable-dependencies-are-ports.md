# 0030 Every replaceable dependency is a port with a conformance suite

## Context
Tool names reached generic code: the broker binary in a unit's argv, `claude` in the container runtime, the vault in core, work types in DDL.

## Decision
Faro owns the Broker, Runner, Deliverer and ExecutionHost ports; core, engine, store, DB, API and schemas speak port words, and only an adapter names its tool. A new work type is a declaration, result schema, role and tests. Each port has one conformance suite and a second adapter (a fake is enough) in `make check`; a real second adapter waits for a real need.

## Why not the alternative
Branching on tools or work types in core makes every replacement a core and schema change and leaks one tool's semantics into the domain.

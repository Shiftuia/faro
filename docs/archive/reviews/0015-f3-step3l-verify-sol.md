> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/exotic-failures.md.

<!-- Narrow verification of fix 3l by Codex gpt-6.2-sol (primary), 27.11. -->

**Realistic major — Rule 1′ fails acceptance check (c).** The table now generates the string validators and wire guidance for keys, lengths, control characters, and reserved IDs. The wire description covers the original `continue research` case. Core still hand-writes option-ID uniqueness and default membership in both result validation and decision parsing. For example, a blocked result with only option `go` and `default_option: "use-backup"` passes both JSON Schemas and takes the `invalid_output` path. The generated default validator only checks text, and the generator test’s denylist misses both handwritten checks. The full schema also leaves the three supported length bounds in prose. A read-only schema probe confirmed it accepts a 201-character label, a 65-character ID, and a 4,001-character question. [Generator](internal/contractgen/agent_constraints.go:391) · [Core checks](core/task/validate.go:961) · [Generator test](internal/contractgen/main_test.go:405)

**Exotic regression — a non-shipped graph can strand an existing task.** A declaration that routes `blocked` directly to another stage could previously store a result with option ID `continue research`. With 3l, aggregate validation rejects that stored result before dispatching the next event. This produces an explicit error. I found no new realistic blocker, major regression, or silent corruption on the shipped graph. [Graph validation](core/graph/graph.go:205) · [Stored-result validation](core/task/validate.go:129)

**Carry-overs verified.** Review 0014’s three exotics are registered as X-12 through X-14. `NextDeadline` is listed under **Next**, item 4, as a step 4/5 carry-over. [Exotic register](docs/exotic-failures.md:18) · [Status](docs/status.md:43)

Graph tooling was unavailable, so I traced source directly. `git diff --check d694520..HEAD -- . ':!plan'` exited 0. The Go suite was outside the read-only verification.

**fix step needed**
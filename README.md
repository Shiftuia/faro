# faro

Faro is the deterministic executor for Dima's AI-agent work, v2 of `shuffler` (frozen). It runs typed work items through declared stage graphs on Dima's subscriptions, keeps its own task store in SQLite, and takes host capacity from a resource broker (`hostres` or none). Ф3 runs one work type, `research` (execute without Internet access, then deliver to the vault); later phases add plan, checks, review, integrate, deploy and verify.

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

- [Specification](docs/SPEC.md): behaviour, invariants, design, requirements, acceptance scenarios and the delivery plan.
- [Status](docs/status.md): what is next, known defects and what is not verified yet.
- [Decisions](docs/decisions/): the active architecture and process decisions and why.
- [Contributor and agent guide](AGENTS.md): commands, hard rules, package map and skills.

Regenerate contract code with `make contracts` and verify everything with `make check`.

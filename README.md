# faro

Faro is the deterministic executor for Dima's AI-agent work. It runs typed tasks through declared stage graphs on subscription CLIs, keeps its own task store in SQLite, and takes host capacity from a resource broker behind its own port (`hostres`, or none). The Linux deployment runs offline research under brokered capacity; see Status for delivery and what is verified live.

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

- [Specification](docs/SPEC.md): desired behaviour, invariants, design, requirements and acceptance scenarios.
- [Status](docs/status.md): what is next, known defects and what is not verified yet.
- [Decisions](docs/decisions/): the active decisions and the alternatives they reject.
- [Contributor and agent guide](AGENTS.md): commands, hard rules, package map and skills.

Regenerate contract code with `make contracts` and verify everything with `make check`.

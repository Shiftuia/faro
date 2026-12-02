# faro

Faro is the deterministic executor for Dima's AI-agent work. It runs typed tasks through declared stage graphs on subscription CLIs, keeps its own task store in SQLite, and takes host capacity from a resource broker behind its own port (`hostres`, or none). The Linux deployment runs offline research under brokered capacity; see Status for delivery and what is verified live.

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

- [Specs](openspec/specs/): behaviour, one capability per directory, each requirement with the scenarios and tests that pin it.
- [Decisions](openspec/decisions.md): the decisions in force and the alternatives they reject.
- [Status](docs/status.md): what is next, known defects and what is not verified yet.
- [Contributor and agent guide](AGENTS.md): commands, rules, change flow, package map and traps.

Regenerate contract code with `make contracts` and verify everything with `make check`.

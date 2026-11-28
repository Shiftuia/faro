# faro

Faro is the deterministic executor for Dima's AI-agent work. It is v2 of `shuffler` (`~/dev/shuffler`, frozen). It runs typed work items through declared stage graphs on Dima's subscriptions, with host resources leased from `hostres` (`~/dev/hostres`). Ф3 runs one work type, `research` (execute → deliver to the vault); later phases add plan, checks, review, integrate, deploy, and verify.

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

Status: **Ф3** — steps 1, 3, and pre-step-4 hardening (H2/H2e) landed in `main`; see [docs/status.md](docs/status.md). Start with [docs/SPEC.md](docs/SPEC.md) (what Faro does, FR/NFR IDs, and Ф3 exit criteria), [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) (how Faro works, step plan, and rationale), and [docs/INVARIANTS.md](docs/INVARIANTS.md) (one-page rules and `hostres` handoff). Regenerate models and wire copies with `make contracts` and verify the module, contracts, docs gates, lint, architecture rules, and tests with `make check`. The plan of record is in the vault: `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md`.

Decisions: [docs/decisions.md](docs/decisions.md). Exotic failures: [docs/exotic-failures.md](docs/exotic-failures.md). Implementation status: [docs/status.md](docs/status.md).

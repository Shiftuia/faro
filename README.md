# faro

Faro is the deterministic executor for Dima's AI-agent work. It is v2 of `shuffler` (~/dev/shuffler, frozen). It runs typed work items through declared stage graphs on Dima's subscriptions, with host resources leased from `hostres` (~/dev/hostres). Ф3 runs one work type, `research` (execute → deliver to the vault); later phases add plan, checks, review, integrate, deploy and verify.

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

Status: **Ф3** — step 1 in `main`, step 3 in review; see [docs/status.md](docs/status.md). Start with [docs/phase-3-slice.md](docs/phase-3-slice.md) (what Ф3 builds, in 14 one-run steps with their hostres gates), then the ADRs in `docs/adr/` and the recovery cases in [docs/acceptance-scenarios.md](docs/acceptance-scenarios.md). Regenerate models and wire copies with `make contracts` and verify the module, contracts, lint, architecture rules and tests with `make check`. The plan of record is in the vault: `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md`.

Decisions (what, when, by whom, why): [docs/decisions.md](docs/decisions.md). Implementation status: [docs/status.md](docs/status.md).

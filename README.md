# faro

Faro is the deterministic executor for Dima's AI-agent work. It is v2 of `shuffler` (~/dev/shuffler, frozen). It runs typed work items through declared stage graphs on Dima's subscriptions, with host resources leased from `hostres` (~/dev/hostres). Ф3 runs one work type, `research` (execute → deliver to the vault); later phases add plan, checks, review, integrate, deploy and verify.

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

Status: **design complete (Ф1): reviews 0001–0003 applied (steps 04–06), step 06 cut the design to the Ф3 exit gate, step 07 closed verification 0004.** No paper review follows; the acceptance scenarios, run as fault-injection tests, verify the design from here. There is no code yet. Start with [docs/phase-3-slice.md](docs/phase-3-slice.md) (what Ф3 builds, in 14 one-run steps with their hostres gates), then the ADRs in `docs/adr/` and the recovery cases in [docs/acceptance-scenarios.md](docs/acceptance-scenarios.md). Check the design package with `python3 -I scripts/validate_contracts.py`. The plan of record is in the vault: `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md`.

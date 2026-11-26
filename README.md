# faro

Faro is the deterministic executor for Dima's AI-agent work. It is v2 of `shuffler` (~/dev/shuffler, frozen). It runs typed work items through declared stage graphs: plan, execute, checks, review, integrate, deploy, verify, deliver. Agent CLIs (claude, codex, agy) run on Dima's subscriptions, and host resources come from leases in `hostres` (~/dev/hostres).

The name comes from the faro shuffle, the perfectly deterministic riffle shuffle.

Status: **design phase (Ф1)**. There is no code yet. The plan of record is in the vault:
`~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md`.

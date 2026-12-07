# Decisions in force

Each entry: the decision, why, and a rejected alternative only where it keeps coming back. An old ADR number stays as the entry's handle because code and tests cite it.

- **One writer, pure core (ADR 0001).** One Go binary over SQLite WAL; the engine commits each input with its events and outbox rows in one transaction; pure `core/*` decides, adapters act. Why: applying a read in a later transaction reopens the race. Not Postgres, Temporal, DBOS or a second writer.
- **Faro owns its task store (ADR 0002).** A tracker is only an intake or reporting adapter: none can claim inside Faro's transaction. Not Kanban, Jira, GitHub Issues or vault cards as task state.
- **Exact numbers, tagged unions (ADR 0004).** Every schema number is a `contract.Decimal`; unions are tagged nullable objects; agent outputs use the Claude ∩ OpenAI subset via wire copies derived at load from declared result schemas. Not `oneOf`, not `float64`.
- **Reconcile without bound (ADR 0006).** A lost reply is replayed or looked up until a confirmed answer. Not a bounded give-up, which orphans a real grant.
- **Crash-only daemon start (ADR 0018).** The writer alone commits run transitions; a new daemon follows a live unit to its own end, never submitting one, and collects or drains a quiet one. Why: the payload owns the turn, so a daemon kill costs no work. Not stopping a live turn because its daemon died, nor a wrapper-to-daemon admission channel.
- **Host state from explicit config (ADR 0020, ADR 0031).** Fresh checkout per attempt at a private pin; Git reads no user config and gets only the configured helper; executables are absolute; broker events start at the head; the same-UID peer is the configured owner. Not the user's Git, PATH or broker history.
- **Faro serves its own read-only UI (ADR 0022)** over `/v1`, embedded by HQ. Not a UI rebuilt in HQ, a second client outside Faro's gate.
- **One rootless container per run, default network (ADR 0026)**, inside the lease unit: file and resource isolation, as the owner's own agents have open internet (2026-12-04). Not rootful Docker, a shared container or tool permission lists alone.
- **Upgrades without compatibility code (ADR 0028).** Drain, resubmit superseded work, forward migrations only, applied by Faro's own runner at startup after a copy (no goose: one ledger, `user_version`); a breaking change needs the owner and a runbook, and an older epoch is refused, never converted. Why: compatibility branches are paths nothing exercises.
- **Turn-scoped token (ADR 0029).** A Claude turn's token reaches only the turn's `podman exec` environment and is re-validated before each turn. Not container-wide `--env`, an env file or a mounted Claude home. A Codex account is its mounted home: ADR 0033.
- **Codex runner (ADR 0033).** An account is its CODEX_HOME, mounted read-write, shared, never copied; a limit moves to the next account or candidate.
- **Read-only git credential in dev containers (owner, 2026-12-05).** A configured read-only token file is mounted into `rw-main` and check containers: the agent and any dependency can read every repository it reaches; pushing stays a host-side Faro step. Not a token in env, argv or the tree.
- **Ports, not tools (ADR 0030).** Faro owns the Broker, Runner, Deliverer and ExecutionHost ports; a new work type is data. Not branching on tools or work types in core.
- **A deliver job has no worktree (ADR 0032).** The Deliverer commits and pushes in the target's clone.
- **No regex.** An exception needs the owner's approval recorded here.
- **No fallback and no cached checks.** With the broker down Faro waits and never assumes a mode; the launcher reads the lease anew; the token is checked before every turn.
- **Rare failures** are met generically (crash-only restart, one fail-closed check); silent corruption is fixed however rare; accepted residuals are `AND` clauses (X-n) under their requirement.
- **Delivery (ADR 0011, ADR 0013).** A separate run writes acceptance tests first; tests, code and review come from different model families; at most two review rounds, residue to `docs/status.md`; reuse a primitive before new machinery; one class in two consecutive rounds triggers a design review. Why: self-review shares blind spots.
- **Review on a second family (owner, 2026-12-06).** `dev.repo` review routes to Codex first and to Claude when every Codex account is at its limit; real Codex reviews ran from v0.30.0 (#930, #979). Tests and implement stay on different Claude models.
- **Docs.** Behaviour lives only in `openspec/specs`; changes arrive as deltas whose archived result is checked before code; no ADR files, repo skills or change archive. Why: restated text drifted.
- **Ids.** Ids absent from specs are reserved or retired; never reused. Obsolete ids: FR-42, FR-43, FR-44, FR-45, FR-46 (hostres behaviour, not Faro's), NFR-8, NFR-10 (working rules in `AGENTS.md`), FR-110 (escalation, retired: research that leads to code is a new intake).

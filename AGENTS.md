# Working on Faro

Faro is the deterministic executor for Dima's AI-agent work: typed tasks run through declared stage graphs on subscription CLIs, with state in its own SQLite store and the capacity of each run taken from a resource broker behind a Faro-owned port. The desired system is `docs/SPEC.md`; current work and gaps are `docs/status.md`; active decisions are `docs/decisions/`. Load a skill below when the task touches its domain.

## Commands
- `make check` — the merge gate. Run it before every commit as `GOFLAGS="-count=1 -trimpath" TMPDIR=<short dir> make check` with `~/go/bin` on `PATH` (go-arch-lint); on macOS give TMPDIR a resolved path such as `/private/tmp/<dir>` (K-82). It regenerates contracts and fails on drift or untracked output, runs doccheck, `go vet`, golangci-lint (with a separate config for the sqlc package), go-arch-lint and `CGO_ENABLED=0 go test ./...`, then prints any hostres checkout drift.
- `make contracts` regenerates the models, decoder registry, gate table, profiles, research constraints and wire copy from `contracts/`. `sqlc generate` regenerates `store/internal/sqlcgen` from `db/queries/`. Never edit generated files by hand.
- `go run ./tools/doccheck` checks only the documentation rules.
- `go test -short ./acceptance/...` is the quick loop; see the acceptance-tests skill.

## Hard rules
- **No regex anywhere:** no `regexp` import in this module (tests and tools included), no `pattern` or `patternProperties` in a schema, no regex-valued lint exclusion, no `LIKE`, `GLOB` or `REGEXP` in SQL. Parse with typed fields and plain string functions. Exceptions need Dima's approval in an ADR.
- **Ids:** identities are UUIDv7 generated outside the pure core; order, cursors and fencing use the writer's `seq`; unit names use 32 hex digits. Only the kernel `boot_id`, CLI session ids and an adapter's own request ids may be other UUIDs.
- **Never run other agent CLIs** (agy, gemini, claude, codex or similar) from a task.
- **Never open `.env` files or anything under `_secrets`**, and never print tokens or secrets.
- **The implementing run never edits `acceptance/`.** The acceptance author owns it; report a wrong test with evidence in the step result's `questions`.
- **Tests and code are written by different model families**, and no family reviews its own code (ADR 0013).
- **External systems** sit behind a Faro-owned port; core, engine, store, DB, API and schemas speak port words only, and names of people or agents are data (ADR 0015). Every replaceable dependency (broker, agent runner, delivery target, execution host, tracker) is a port with a conformance suite and a second adapter in `make check`; a new work type is data, never a core or DDL change (ADR 0030).
- **Read-only:** shuffler v1 (`~/dev/shuffler`), Hermes (`~/.hermes/kanban.db`), the vendored pin `contracts/hostres/`, and the host (automation Ansible owns host configuration and CLI versions).
- The pure core imports no IO, clock, randomness or DB (INV-1); only the engine writes the database (INV-9); fail closed on anything unknown (INV-3).
- A byte change to `db/migrations/0001_init.sql` changes the schema fingerprint and refuses existing databases (ADR 0009): touch it only for a real schema change.

## How work is done
- Plan of record: `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md` and its decision journal ("Журнал решений", accepted; do not re-litigate). Report a real conflict in `questions` with evidence and an alternative.
- A brief carries numbered `AC-n`, a kill metric and a date for the feature (NFR-10), and the spec's Invariants section (`docs/SPEC.md`, INV-1 to INV-23) whole. Every step run returns a structured JSON result: status, one acceptance entry per `AC-n` with evidence, commits, files, and `questions` with the default applied.
- Each step starts from its brief, then a separate acceptance run, a cross-family spec-and-tests gate, then contracts, DDL and logic (ADR 0013). Prefer an existing primitive over new machinery; at most two review rounds per step (ADR 0011); audit every read/apply boundary (ADR 0010); fix by consequence and register the rare (ADR 0012).
- Work on the step branch; commit in logical pieces; push as the step directs; never force-push.
- A new active, non-obvious decision gets an ADR (≤ 25 lines with Context, Decision, Consequences and Status) in the change commit. Keep active ADRs only. Record replacements in new ADRs and delete superseded or rejected records. Git preserves the history.
- Update `docs/status.md` (Next, Known defects, Not verified only) in the commit that changes the state.
- Write repo material in English. Working briefs and step reports go in untracked `plan/`; scratch files under `$TMPDIR`.

## Documentation rules (enforced by `tools/doccheck`)
- Markdown is allowed only at: `AGENTS.md` (≤ 100 lines), `CLAUDE.md` (exactly `@AGENTS.md`), `README.md` (≤ 30), `docs/SPEC.md` (byte budget in doccheck), `docs/status.md` (≤ 150), `docs/decisions/<nnnn>-<slug>.md` (≤ 25), `.agents/skills/<name>/SKILL.md` (≤ 300) with optional `references/`, and short `acceptance/<step>/README.md` (≤ 60).
- doccheck reads the files in the git index: stage a new document before running it.
- Backticked repo paths and link targets must exist. A backticked path without a file extension is checked only under an existing top-level directory, so cite a path that may not exist (planned or removed) as a Markdown link. Keep a link's `](target)` and a reference definition's target on one line.
- Every cited `INV-n`, `FR-n`, `NFR-n`, scenario id (`G-`, `L-`, `R-`, `P-`) and `X-n` must be defined (spec list items opening with a bold id; register rows of the failure-triage skill), and every `ADR NNNN` must exist. Write a sibling id as `hostres FR-n`; it is not checked. Markdown never cites retired `D-` or `ADR-` ids.
- Every `INV-n` is cited by a `// INV-n` comment in a non-empty test function that `make check` compiles. doccheck checks only where the citation sits; whether the test proves the invariant is for review.
- Code comments explain why. Allowed references are `INV-n`, `ADR NNNN` and `S-n`. Schema descriptions and query comments become Go comments, so the same rule applies to them.
- Skill frontmatter is flat YAML with exactly `name` (the directory name) and a `description` that begins "Use when"; quote a value that contains `: ` or ` #`. Fenced blocks never define ids or headings.
- `.claude/skills` is a tracked symlink to `../.agents/skills`.

## Package map
| Path | What it is |
|---|---|
| `contracts`, `contracts/examples` | JSON Schemas (single source), examples, `api.v1.yaml`, generated `contracts/wire/`, vendored `contracts/hostres/` |
| `contract`, `contract/decode` | generated validator-free models and enums; strict decoder registry |
| `internal/contractgen` | the generator behind `make contracts` |
| `core/task`, `core/ops`, `core/queue`, `core/graph` | pure aggregates, the queue evaluator, stage graphs |
| `notify` | pure notification builder |
| `worktype`, `config/work-types` | byte-only declaration loader; the `research` declaration |
| `config`, `roles` | strict TOML config; roles at the pinned agent-skills commit |
| `store`, `db` | the only SQLite access; goose migration, sqlc queries, generated `store/internal/sqlcgen` |
| `engine`, `dispatch`, `api` | the single writer loop; outbox dispatch; the `/v1` write handlers |
| `broker`, `adapters/hostres` | the resource broker port with `none`, and the hostres adapter |
| `internal/claudecli` | the Claude CLI's wire protocol (argv, stream, watchdogs, cost), shared by every runner that carries its turns (ADR 0025) |
| `adapters/claude` | the Claude CLI runner behind the worker's process port, over `internal/claudecli` |
| `adapters/podman` | the worker's AgentRuntime port: one rootless container per agent run, `internal/claudecli` for its turns, and the trusted model proxy |
| `worker` | stage runs on the host: prepare (repo checkout included), start, recover, stop, collect, `Exec` |
| `cli` | HTTP client for reads and task create. Each read sends one GET. |
| `cmd/faro` | `worker exec`, the client, and the daemon: process lock, config checks, `config.applied`, listeners, peer auth; refuses brokers other than `none` until the host ports exist |
| `acceptance/<step>` | acceptance suites per delivery step |
| `scripts`, `tools/doccheck`, `tools/archcheck` | `check.sh`; the documentation and package-graph checks |

Planned and not yet built: `workspace`, `vault`, `health`, `notifyout`, `gitx`, `sysexec`, `clock`.

## Skills (`.agents/skills`)
- `engine-write-loop` — the single-transaction loop, scheduling and wake-ups, Submit, startup, dispatch, the write API.
- `store-and-migrations` — schema, migrations, queries and sqlc, timestamps and costs, startup checks, the schema fingerprint.
- `architecture` — layer map, ports and adapters, the checks that enforce them.
- `resource-broker` — the broker port, the capacity pass and journal, observations, resets.
- `hostres-adapter` — sessions, `reconcileIntent`, watcher, events, launcher exits, the hostres pin.
- `worker` — run files, spawn mutex, unit reconciliation, recovery, stop, collection, the dispatch runner.
- `work-types-and-tasks` — declarations and the loader, stage graphs, task and run lifecycle, gates, ladder, queue, ops, notify.
- `contracts-and-codegen` — schemas, examples, generated models, strict decoding, wire copies, `make contracts`.
- `roles-and-permissions` — role manifests and bridges, prompt assembly, stage permissions, rootless containers and read-only checks.
- `failure-triage` — diagnosing alerts, stuck runs and gates; the register of rare failures.
- `acceptance-tests` — writing and running acceptance tests, harness rules, each step's criteria and pinned rules.

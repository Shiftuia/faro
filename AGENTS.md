# Working on Faro

Faro is the deterministic executor for Dima's AI-agent work: typed tasks run through declared stage graphs on subscription CLIs, with its own SQLite state and each run's capacity from a broker behind a Faro-owned port. Behaviour is `openspec/specs/` (the only source of truth); decisions in force are `openspec/decisions.md`; next work, known defects and unverified behaviour are `docs/status.md`.

## Commands
- `make check` is the merge gate: contract and sqlc drift, doccheck, vet, golangci-lint, go-arch-lint, `CGO_ENABLED=0 go test ./...`, hostres drift. Run `GOFLAGS="-count=1 -trimpath" TMPDIR=<short dir> make check` with `~/go/bin` on `PATH`; green is three green runs in a row.
- `make contracts` regenerates from `contracts/`; `sqlc generate` regenerates `store/internal/sqlcgen`. Never edit generated files.
- `go run github.com/Shiftuia/doccheck@v1.3.0` checks the documentation rules and previews every open change.
- `go test -short ./acceptance/...` is the quick loop. A hostres re-pin copies `contracts/hostres/` and updates `PIN.json` and `go.mod` in one commit.
- Diagnose with `faro health`, `faro queue`, `faro task show <id>`, the run dir (`exec.json`, `exit.json`, `inv-<n>.stdout`) and `journalctl --user`.

## UI
A task touching `ui/` runs `scripts/ui-shots.sh` (not in `make check`) and reads its PNGs before finishing; review does too.

## Rules
- No regex (INV-2). Never run other agent CLIs from a task. Never open `.env` or `_secrets`; never print tokens.
- The implementing run never edits `acceptance/`; it reports a wrong test as `test_wrong` (test, reason, evidence) when the task's pinned result contract has that outcome, else with evidence in `questions`. Tests and code come from different model families; no family reviews its own code.
- Read-only: the host (automation Ansible owns configuration and CLI versions), `contracts/hostres/` (re-pin only), shuffler v1 and Hermes Kanban until they retire.
- Deterministic tests: fake clock, ids, CLI, broker and git remote; a protocol fake replays a real producer's capture, recorded by a command the brief names; wall time only bounds liveness; agent CLIs, transient units and real cgroups only under `realproc`; git-creating tests set `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1` and `core.hooksPath=/dev/null`. Name tests by behaviour, never assert documentation text, keep test code proportionate.
- Size: at most 2000 lines per package and 80 per function; a feature brief names a kill metric and a checkpoint date.
- Real runs first: a feature is done when a real task exercises it on the host, evidence in `docs/status.md`.
- A review finding names the reachable actor or input under the single-user threat model and whether it blocks; fix reachable silent corruption; at most two review rounds; one class in two rounds or fix chains stops patching for a design review.
- Go comments explain why and cite only `INV-n`, `ADR NNNN` (in `openspec/decisions.md`), scenario ids and `X-n`; production comments never cite `K-n` or `AC-n`. Schema descriptions and query comments become Go comments.
- Markdown only where doccheck allows; briefs go in untracked `plan/`, scratch under `$TMPDIR`. Repo text is English.
- Work on the step branch, commit logical pieces, push, never force-push; a squash commit records the test, code and review families. Update `docs/status.md` in the commit that changes the state.

## Change flow
1. Write `openspec/changes/<id>/proposal.md` and one delta per touched capability, keeping ids.
2. Run `go run github.com/Shiftuia/doccheck@v1.3.0 preview <id>`; only a clean result (budget, requirement length, ids, strict validation) goes on to code.
3. The brief carries numbered `AC-n` and the invariants; a separate run writes acceptance tests; a cross-family gate checks spec and tests; then contracts, DDL and logic.
4. At merge, archive into `openspec/specs/` and delete the change folder; never commit OpenSpec's archive folder.

## Package map
`.go-arch-lint.yml` owns the import matrix; a new package joins it in the same commit.

| Path | What it is |
|---|---|
| `contracts`, `contract`, `contract/decode`, `internal/contractgen`, `jcs` | schemas; generated models; strict decoders; the generator; RFC 8785 canonical JSON (stdlib leaf) |
| `core/task`, `core/ops`, `core/queue`, `core/graph`, `notify` | the pure core |
| `worktype`, `config`, `roles` | declarations; strict TOML config; role manifests at the pinned commit |
| `store`, `db` | the only SQLite access; migrations and queries |
| `engine`, `dispatch`, `api`, `cli`, `ui` | single writer; dispatch; `/v1`/`/ui` handlers; HTTP client |
| `broker`, `adapters/hostres` | the broker port with `none` and `fake`; the hostres adapter |
| `worker`, `worker/prepare`, `worker/delivertest`, `worker/runnertest`, `gitx` | stage runs on the host; checkout, pins and workspaces; the Deliverer suite; hardened git |
| `adapters/claudecli`, `adapters/agycli`, `adapters/podman`, `adapters/systemd`, `adapters/vault`, `adapters/discord`, `adapters/webhook` | Runner adapters; container, service-manager, Deliverer, Notifier; the signed-webhook agent sink |
| `cmd/faro` | `faro serve`, client commands, `worker exec`; composes the adapters |
| `acceptance/<step>`, `tools`, `scripts` | acceptance suites; `archcheck`; `check.sh` |

## Traps
- Any byte change to an applied migration, comments included, refuses every existing database.
- Released schemas are frozen.
- sqlc copies query comments into Go: keep `queue.sql` ASCII-only, qualify columns, cast where it would emit `interface{}`.
- go-arch-lint deep scan is off for `engine`/`dispatch`/`adapterHostres`/`worker`; vocabulary test splits identifiers (`HostresRef` matches).
- `ConfirmCapacity` and `HoldOpenBrokerRuns` callbacks run inside a writer transaction: keep them short, never call the engine.
- Never `git worktree repair` or `prune`; `runGit` ends git with SIGTERM to free locks.
- `RepoCheckout` is test-only; production uses `IndependentCheckout`. A `Systemd` fake answers probes after every earlier submission; its `StopUnit` replaces a queued start and accepts an unknown unit.
- doccheck reads the git index: stage a new or deleted doc first.
- The hostres config schema repeats the session TTL bounds; check them at a re-pin.
- A long `TMPDIR` breaks Unix socket paths; on macOS use a resolved one (`/private/tmp/<dir>`).

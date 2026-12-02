# Faro status

## Next

Order agreed with the owner 2026-12-02; each item is one OpenSpec change.
1. **Host kill run** (work survives failures landed): roll out through automation Ansible (drop `gates.deadline_s.failure` and the stale `FARO_MODEL_PROXY_SOCKET`), then one real research task survives `kill -9` of `faro serve` mid-execute; record its id here.
2. **Notifications sent** (FR-68): `faro serve` claims no `send_notification`, so each stays `pending` and no gate or alert reaches the owner.
3. **Read-only UI** under `/ui/`, embedded by HQ (one screen; HQ side is live).
4. **Runner port** (A-3): runner identity is data per route; the container runtime names no CLI.
5. **Data-only work types** (A-1, A-2, A-4–A-7, A-11): a second work type touches only config, contracts, a role and tests (FR-13). Open enums leave DDL CHECKs; the owner approved one schema break with a wiped database and no migration code (2026-12-02).
6. **`dev.repo-lite`** (branch, `make check`, human merge); then ops and the integrated kill matrix.
7. **Cleanup:** recorded captures for hostres events and the CLI stream (test half); K-98 (typed turn-end outcome, container probe `absent|present|unknown`); deletions: broker history rollback (INV-21), the startup database copy, the in-engine maintenance scheduler, vendored hostres schemas and `PIN.json`, Faro's own hostres HTTP client if the hostres client fits.
8. **Not built, later changes:** drain (`pause` level 2) before a planned restart; `superseded` and `faro task resubmit`; forward migrations at startup; the `cli_untested_version` alert (K-65).
9. **Acceptance READMEs** still point at retired references (doccheck warns); the acceptance author drops them.

Phase exit: three real research tasks `done(delivered)`, one surviving a daemon kill. 2026-12-02: hostres and video-studio delivered (second-brain `352a8c6`, `a8da2a8`); the faro task failed the kill before the fix (item 1).

**Architecture debt** (review 2026-12-02 at f31cf0b; fix with the item that touches it):
- **A-1** (high): open enums (output contract, routing key, stage kind, failure class, cli, event kind) are DDL CHECKs and a changed fingerprint is refused, so a new work type or outcome forces an epoch reset → reference data (item 5).
- **A-2** (high): core hard-codes the research result contract (graph allows only research on execute, hand-written body validator, research-only codegen table); the result is validated twice, by worker and core → result schema named by the declaration, validated once.
- **A-3** (high): no Runner port: podman runtime hard-codes `claude`/claudecli, the worker defaults to claude, the runner is per process not per route → item 4.
- **A-4** (high): stage kind decides the resource model (execute: slot and route, no repo lease; deliver: the reverse), so an agent stage needing a repo lease (`dev.repo-lite`) cannot be declared → declared resource needs per stage.
- **A-5** (high): outcome and routing-key rules live in five places (schema enum, `x-faro-outcomes`, a copy in `core/graph`, a DDL CHECK, the status==routing_key check in worker and core) → generate from the schema.
- **A-6** (high): stage guidance is a Go map keyed by (work type, version, stage), so a declaration bump fails Prepare until a new binary → guidance in the declaration.
- **A-7** (high): `delivery.v1` is git/vault-shaped with rejections validated in core; the vault adapter decodes only research; startup does not check that a target accepts the source contract → port-level delivery result, startup compatibility check.
- **A-8** (medium): the `web` permission is granted and announced but the container has no network, and the integrity check runs only for exactly `[ro]` → refuse `web` until a fetch tool exists.
- **A-9** (medium): the retry ladder (failure class → action) is a switch in core; config holds only numbers → ladder as config data.
- **A-10** (medium): the notifier is wired to Discord inside `notify` and the engine → a Notifier port (item 2).
- **A-11** (medium): the vocabulary test does not scan `worker` nor forbid work-type or deliverer names; 79 of 187 acceptance files assume research → extend the test with item 5.
- Keep: single-writer pure core, the 3-method broker port behind a Journal, the opaque deliverer registry with startup validation, sha-pinned runtime declarations, schema-annotation tables, the DDL enum marker test, fail-closed lookups.

## Known defects
- **K-112** (low): `refreshTranscript` (`worker/collect.go`) trusts only the job's session, so a run that fell back to a fresh session drops its transcript pointer (the file stays under `<run dir>/cli`).
- **K-113** (low): `internal/claudecli` decides the session fallback by `Attempt > 1`, not by the session's origin; an attempt-1 repair whose transcript vanished ends `protocol_error`.
- **K-114** (low): the container's bridge dials `model.sock` at the host path, so a run dir path over ~107 bytes binds but cannot connect (host: 85). Fix: mount at a short fixed path.
- **K-115** (low): a repair that falls back to a fresh session is recorded `initial` (`worker/exec.go`), so the one-repair stop does not hold until the wall budget.
- **K-116** (low): `startProxy` leaves the socket file when `chmod` fails after bind, and binds before `chmod 0600` without a `umask 0177`.
- **K-110** (low): `yamlDoubleQuoted` (`adapters/vault/note.go`) escapes C0 and DEL but writes C1 controls, U+2028/U+2029 and U+FEFF raw. A title containing one lands a note whose front matter strict YAML 1.2 parsers reject; Faro's state stays correct. Fix: escape every rune with `!unicode.IsPrint(r)` as `\uXXXX`.
- **K-111** (low): `.go-arch-lint.yml` allows `worker/delivertest` from production `cmd/faro` and `adapters/vault`, because go-arch-lint cannot exclude test files without regex; nothing stops the memory deliverer being composed in serve. Fix: a depguard rule with `files: ["!**/*_test.go"]` denying `github.com/Shiftuia/faro/worker/delivertest`.
- `TestSlotsDaemon` (acceptance/step7) failed once in 45 gate runs under parallel load; isolated runs pass. If it recurs, capture the failing assertion with `-count=50` under the gate lease.
- **Pilot cursor initialization** (nonblocking): a broker restart between the first health and metrics reads can pair the old instance with the new event head, so the first subscription resets and replays from zero.
- **K-98** (medium): turn end is classified through the error tree (`worker/exec.go`, `adapters/podman/podman.go`, `adapters/podman/turn.go`, `cmd/faro/payload.go`), not one typed outcome. A clean cancellation during `podman info`, `rm` or `create` exits 1 with `worker_exec_failed`; a failed teardown can hide or mislabel the primary error and drops interrupted-turn accounting.
- **K-107** (low): a push refused with no porcelain ref line is treated as ambiguous, so the vault adapter probes, recommits and ends `rejected(push_raced)` after 4 attempts instead of `push_refused`. Fails closed; the failure gate shows the wrong cause.
- **K-108** (low): the vault adapter returns local IO faults (a corrupt `intent.json`, a full disk) as an error, which the port reserves for the context ending; the run ends `lost` with a per-run signature and the breaker never trips. Return them as `failed(spawn_error)`.
- **K-109** (low, core bug only): `worker.Exec` enters the payload before checking a job's invocation, so a malformed agent job ends `lost` instead of `spawn_error`; enter the payload inside the deliver branch.
- **K-99** (low): `adapters/systemd/systemd.go` ignores the result of `stop()` for the handshake's `AfterFunc`; a deadline between `Hello` and `stop()` can close a connection just cached (one transient error, no leak).
- **Upgrade path not built** (medium): see Next 7. Until then, replace the daemon only when no run is `starting` or `running`.
- **Slice-name inference** (low, open dependency): the hostres adapter infers the lease of an `enforcement_error` from the slice name (`adapters/hostres/events.go`); it drops that once hostres puts `lease_id` on the event.
- **K-100** (low): `roles.InstallSkills` with an empty destination targets the working directory (`roles/skills.go`); production always passes an absolute path.
- **K-88** (low): `podman.Runtime.Close` treats any inspect failure as an absent container, and a container vanishing between `ps` and `inspect` aborts the startup sweep.
- **Alerts never cleared** (minor): nothing clears `broker_history_reset` or `broker_contract`, so health stays yellow after one; `broker_session_lost` is declared and never raised. Goes with Next 5.
- **Spec gaps** (low; code and tests still pin each; add with the next change to that capability): run-isolation: no new privileges, containers named by run id and removed before start, the per-data-directory `deployment-id` file; crash-recovery: a launcher refusal of a `held` reservation waits 30 s for the loss, a failed unit stays loaded for `GetUnit`, the full refused-report list, a run's commands dispatch in `seq` (`stop_job` exempt); lease-reconciliation: a refused release is retried, a `draining` lease is polled until terminal, imported warnings open no alert; store-and-startup: derived-id bytes (SHA-256 of the 16 UUID bytes, then the cursor as big-endian uint64); gates: a `system` answer needs the default at or after the deadline; work types: terminal outcomes equal reachable end outcomes; queue: the watched set is a reference plus an unsettled observation; escalation children drop role override, `reject_if_paused` and `rerun_of_task_id`; INV-4: no lone surrogates, limits only lowered; the config selector may name tools; other over-budget answers are `internal`; off Linux `faro serve` serves intake and reads only; the worker in the unit owns watchdogs and raw streams. Round-2 verify leftovers: a `starting` deliver takes `stopping(cancel)` plus `stop_job`, a `running`/`stopping` deliver takes `pending_intent = cancel` (task-lifecycle); the transition guards pinned by `TestTransitionTable` (admitted needs `ts ≥ retry_after` and a route for execute; `ended(stopped)` needs `stop_cause = cancel`; claims only from `queued` at `current_stage`); intake naming an unknown linked task is `404 unknown_task`; a rerun of an escalated task names the child as `parent_task_id`; acceptance-author knowledge (seed replay, adapter checklist in `tools/archcheck`, example files, codec list, both commit orders); rejected alternatives of the former ADRs 0008 and 0025 (cross-history reconciliation, a cost ledger beside the CLI).
- **K-2** (minor): nothing creates the first scheduled `run_maintenance`, so scheduled GC and backups never start. Removed with the in-engine scheduler (Next 5).
- **K-10, K-11, K-13** (rollback machinery, removed by Next 5): a live broker database restore can stall reconciliation in `starting`, reset history needlessly, or leave one lease until its session TTL. Stop Faro before restoring its broker.
- **K-12** (minor): comments in `db/migrations/0001_init.sql` cite retired ids; its bytes feed the schema fingerprint (INV-23), so they change only with a real schema change.
- **K-14** (minor, tooling): doccheck misses a split reference under three-digit numbered lists and rejects literal Markdown link delimiters in prose.
- **K-16** (minor, tests): L-8 ordering checks assert before Faro applies the reply (`acceptance/step7/slots_paths_linux_test.go`).
- **K-17** (minor, tests): slots tests assume wall-clock bounds (`acceptance/step7/slots_daemon_linux_test.go`); wait on committed state instead.
- **K-18** (minor, tests): killing the test process can orphan its slots daemon (no parent-death signal).
- **K-31** (minor, tooling): go-arch-lint deep scanning is off for `engine` and `adapterHostres` (`.go-arch-lint.yml`); archcheck still applies.
- **K-36** (minor): the writer accepts a stop's `stage_run.started` naming no reference while the run's request is unanswered (`engine/transitions.go`), against G-2b; an acceptance test expects it. Fix in an acceptance run.
- **K-43** (minor): a repo contract's `env` is schema-checked only and never reaches the run (`worker/repo.go`).
- **K-48** (medium): read answers are capped at 64 MiB only when sent; the events batch and other documents are built whole first (`engine/read_lists.go`, `api/read.go`).
- **K-49** (minor): the CLI reads up to 64 MiB of a non-200 body before checking status (`cli/cli.go`).
- **K-50** (minor): a broker sample with duplicate JSON keys can collapse to the current reference (`engine/read_live.go`); detail handlers ignore malformed query strings.
- **K-51** (minor, tests): `acceptance/step12/r1_test.go` lost the direct count of `stage_run.admitted` and the strictly-after-deadline probe.
- **K-65** (minor): no runner CLI version is read, so `cli_version` is null and `cli_untested_version` never fires (FR-28).
- **K-69** (medium): before opening a transcript, collection checks only `n >= 1`; two invocations sharing one `n` still authorize the read (`worker/collect.go`).
- **K-72** (low): early socket validation can mask lock contention; a NUL in the lock path yields an untyped error.
- **K-73** (low): with several bind callbacks, a later failure can leave an earlier listener open.
- **K-74** (medium): a clone configured with `fetch.bundleURI` can write `refs/bundles/*` during Prepare's fetch.
- **K-75** (medium): a `git fetch` can outlive a daemon-only kill and write its pin after the next startup sweep.
- **K-76** (medium): two repo ids sharing one clone path collide on the run's pin ref.
- **K-82** (low, tests): `TestPrepareRetryUsesFreshCheckout/stale-registration` compares paths literally and fails on macOS; use a resolved `TMPDIR` such as `/private/tmp/<dir>`.

Closed as won't fix: K-30 (stale), K-70, K-71, K-80, K-84 and K-85 (outside the single-user threat model; the copy goes with Next 5), K-77 (pin cleanup is worded best effort).

## Not verified
`make check` runs the daemon with temporary SQLite databases and Git repositories, fake D-Bus, Podman and process ports, and on Linux a private slots broker built from the pinned module. It runs without `realproc`.

Pilot evidence (2026-12-02, Faro v0.2.0, hostres v0.10.0): task `01a23482-7a4d-72d5-b1ce-0d4d9c819135` completed `execute` against a GitHub remote with the pinned `research` role. Lease granted in 12 ms; execute ran 203 s, peaked at 3.4 GB and cost $1.78; it produced a 19 KB cited result. `deliver` failed with `spawn_error` because vault delivery was not built, and the owner cancelled at the gate. This run proves the production `faro serve` composition with broker `hostres`, the D-Bus systemd port, a transient unit running `worker exec` inside a real lease, the rootless container behind the model proxy, the Claude CLI's flags, session id, allowed environment and headless permissions, a fetch through the configured credential helper, and the pinned role and skills.

| Behaviour | What proves it | Owner |
|---|---|---|
| Restart and `kill -9` recovery with real units | G-1a–G-1d, G-1g–G-1i, G-2, G-2b–G-2e, G-2g, L-2 on the host | kill matrix |
| Container isolation, read-only mounts, restricted model egress, lease loss, stop and OOM on the host | `go test -tags realproc ./acceptance/step10` on the host; L-1, L-3b, L-5–L-7, R-3; a real stop and an OOM settle without swap or orphans | kill matrix |
| Claude runner beyond the happy path: transcript offsets, cumulative cost across a resume, `transient` shapes, a rejected seven-day window, watchdog signals in a real unit | recorded captures replayed; a resumed real task | Runner port |
| Repo checkout edges: concurrent fetches of one clone, a clone missing on first use, a fetch failing other than by its time limit, a contract that is not a regular file | acceptance cases over Prepare with temporary repositories | acceptance author |
| Vault delivery | a real `second-brain` push; G-3, G-3b, G-3d, G-3e and G-1e pass in `TestVaultPassesTheDelivererSuite` against a bare remote; G-3f only with the memory Deliverer; G-3c and G-3g have no test | kill matrix |
| Notifications (once the sender lands, Next 7) and gate answers | a real webhook delivers a gate, `command.finished` is recorded, an answer arrives | ops |
| Maintenance, health and alerts | R-4, R-5, R-7; a backup restored with integrity and event-count checks | ops |
| Read API and CLI over many real runs | the 7 reads and the CLI on a populated database; R-1 | ops |
| Integrated kill matrix | every scenario rerun on the host | kill matrix |
| Exit gate and the read-only UI (not built) | three real research tasks through delivery, one with a daemon restart, shown in the UI | after Next 5 |
| Decision-gate deadline overflow (checked addition, no test) | a decision-gate case in `acceptance/step3/review0007_test.go` | acceptance author |

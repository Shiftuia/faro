# Faro status

## Next

1. **Recorded captures.** Replace the hand-built hostres events in `cmd/faro/broker_events_linux_test.go` and the hand-built CLI stream with the pilot's recorded captures (test half).
2. **Runner port.** Runner identity is data; the container runtime names no CLI.
3. **Data-only work types.** A second work type with its own result schema touches only config, contracts, a role and tests: no core or DDL change.
4. **K-98.** One typed turn-end outcome and a container probe `absent|present|unknown`, pinned by a structural test.
5. **Deletions.** Broker history rollback (ADR 0008, INV-21; a reservation the broker no longer knows becomes `lost` and retries), the startup database copy, the in-engine maintenance scheduler (an external timer replaces it), the vendored hostres schemas and `PIN.json` (`go.mod` is the pin), and Faro's own hostres HTTP client if the hostres client fits.
6. **Then** three real research tasks through delivery, one with a daemon kill, visible in the read-only UI (ADR 0022); then Ф4 `dev.repo-lite` (branch, `make check`, human merge); then ops and the integrated kill matrix. Kill metric: no real research task is `done(delivered)` by 2026-12-04. Needs the owner's `second-brain` `faro-contract.toml` on origin/main; record the first real task's id and `ref@commit` here once it lands.

Pilot checkpoint (NFR-10), 2026-12-08: pause rollout if a foreign broker event queues a notification, or a host run shows a lease escape, a cancellation taking 5 s or more, or an OOM leaving swap or orphans. Unscheduled: a controlled fetch tool for research web access; nightly Go fuzzing of decoders, config and core transitions.

## Known defects
- **K-110** (low): `yamlDoubleQuoted` (`adapters/vault/note.go`) escapes C0 and DEL but writes C1 controls, U+2028/U+2029 and U+FEFF raw. A task title may contain any of them, and strict YAML 1.2 parsers reject a raw C1 rune as non-printable. A title containing one lands a note whose front matter does not parse; Faro's state stays correct. Fix: escape every rune with `!unicode.IsPrint(r)` as `\uXXXX`.
- **K-111** (low): `.go-arch-lint.yml` allows `worker/delivertest` (the conformance suite and its memory deliverer) from production `cmd/faro` and `adapters/vault`, because go-arch-lint cannot exclude test files without regex; nothing stops the memory deliverer being composed in serve or the payload. Fix: a depguard rule with `files: ["!**/*_test.go"]` denying `github.com/Shiftuia/faro/worker/delivertest`.
- `TestSlotsDaemon` (acceptance/step7) failed once in 45 gate runs under parallel load; isolated runs pass. If it recurs, capture the failing assertion with `-count=50` under the gate lease.
- **Pilot cursor initialization** (nonblocking): a broker restart between the first health and metrics reads can pair the old instance with the new event head, so the first subscription resets and replays from zero.
- **K-98** (medium): turn end is classified through the error tree (`worker/exec.go`, `adapters/podman/podman.go`, `adapters/podman/turn.go`, `cmd/faro/payload.go`), not one typed outcome. A clean cancellation during `podman info`, `rm` or `create` exits 1 with `worker_exec_failed`; a failed teardown can hide the primary error or mislabel it as a cancelled launch; a teardown failure drops interrupted-turn accounting.
- **K-107** (low): a push refused with no porcelain ref line (a credential helper that may fetch but not push) is treated as ambiguous, so the vault adapter probes, recommits and ends `rejected(push_raced)` after 4 attempts instead of `push_refused`. Fails closed; the failure gate shows the wrong cause.
- **K-108** (low): the vault adapter returns local IO faults (a corrupt `intent.json`, a full disk) as an error, which the port reserves for the context ending; the run ends `lost` with a per-run signature and the same-failure breaker never trips. Return them as `failed(spawn_error)`.
- **K-109** (low, core bug only): `worker.Exec` now enters the payload before checking a job's invocation, so a malformed agent job ends `lost` instead of `spawn_error`; enter the payload inside the deliver branch.
- **K-99** (low): `adapters/systemd/systemd.go` ignores the result of `stop()` for the handshake's `AfterFunc`; a deadline between `Hello` and `stop()` can close a connection just cached (one transient error, no leak).
- **Upgrade path not built** (medium): no forward migration at startup (a changed fingerprint is refused), no `superseded` or `faro task resubmit`, and no `drain` (FR-78; SPEC "Upgrades", ADR 0028). Until then, replace the daemon only when no run is `starting` or `running`.
- **Slice-name inference** (low, open dependency): the hostres adapter infers the lease of an `enforcement_error` from the slice name (`adapters/hostres/events.go`); it drops that once hostres puts `lease_id` on the event.
- **K-100** (low): `roles.InstallSkills` with an empty destination targets the working directory (`roles/skills.go`); production always passes an absolute path.
- **K-88** (low): `podman.Runtime.Close` treats any inspect failure as an absent container, and a container vanishing between `ps` and `inspect` aborts the startup sweep.
- **K-2** (minor): nothing creates the first scheduled `run_maintenance`, so scheduled GC and backups never start. Removed with the in-engine scheduler (Next: Deletions).
- **K-10, K-11, K-13** (rollback machinery, removed by Next: Deletions): a live broker database restore can stall reconciliation in `starting`, reset history needlessly, or leave one lease until its session TTL. Stop Faro before restoring its broker.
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

Closed as won't fix:
- K-30 (composition test runs through an overlay): closed without code, stale.
- K-70 (another UID replaces the socket directory): outside the single-user threat model.
- K-71 (linked `faro.db` aliases a database): outside the single-user threat model.
- K-77 (pin cleanup worded as guaranteed): closed; the docs now say best effort.
- K-80 (preflight accepts a WAL changed by a foreign writer): outside the single-user threat model.
- K-84 (a foreign writer changes the database between preflight and open): outside the single-user threat model.
- K-85 (preflight copies the whole database): outside the single-user threat model; the copy goes with Next: Deletions.

## Not verified
`make check` runs the daemon with temporary SQLite databases and Git repositories, fake D-Bus, Podman and process ports, and on Linux a private slots broker built from the pinned module. It runs without `realproc`.

Pilot evidence (2026-12-02, Faro v0.2.0, hostres v0.10.0): task `01a23482-7a4d-72d5-b1ce-0d4d9c819135` completed `execute` against a GitHub remote with the pinned `research` role. Lease granted in 12 ms; execute ran 203 s, peaked at 3.4 GB and cost $1.78; it produced a 19 KB cited result. `deliver` failed with `spawn_error` because vault delivery is not built, and the owner cancelled at the gate. This run proves the production `faro serve` composition with broker `hostres`, the D-Bus systemd port, a transient unit running `worker exec` inside a real lease, the rootless container behind the model proxy, the Claude CLI's flags, session id, allowed environment and headless permissions, a fetch through the configured credential helper, and the pinned role and skills.

| Behaviour | What proves it | Owner |
|---|---|---|
| Restart and `kill -9` recovery with real units | G-1a–G-1d, G-1g–G-1i, G-2, G-2b–G-2e, G-2g, L-2 on the host | kill matrix |
| Container isolation, read-only mounts, restricted model egress, lease loss, stop and OOM on the host | `go test -tags realproc ./acceptance/step10` (AC-8 to AC-10) on the host; L-1–L-3b, L-5–L-7, R-3; a real stop and an OOM settle without swap or orphans | kill matrix |
| Claude runner beyond the happy path: transcript offsets, cumulative cost across a resume, `transient` shapes, a rejected seven-day window, watchdog signals in a real unit | recorded captures replayed; a resumed real task | Runner port |
| Repo checkout edges: concurrent fetches of one clone, a clone missing on first use, a fetch failing other than by its time limit, a contract that is not a regular file | acceptance cases over Prepare with temporary repositories | acceptance author |
| Vault delivery | a real `second-brain` push (G-1e, G-3, G-3b–G-3g pass against a bare remote in `adapters/vault`) | kill matrix |
| Discord notifications and gate answers | a real webhook delivers a gate, `command.finished` is recorded, an answer arrives | ops |
| Drain before a planned restart (ADR 0028) | a drain stops admission and the restart finds no active run | ops |
| Maintenance, health and alerts | R-4, R-5, R-7; a backup restored with integrity and event-count checks | ops |
| Read API and CLI over many real runs | the 7 reads and the CLI on a populated database; R-1 | ops |
| Integrated kill matrix | P-2: every scenario rerun on the host | kill matrix |
| Ф3 exit and the read-only UI (not built) | three real research tasks through delivery, one with a daemon restart, shown in the UI | after Next: Deletions |
| Decision-gate deadline overflow (checked addition, no test) | a decision-gate case in `acceptance/step3/review0007_test.go` | acceptance author |
| Skills symlink in each CLI | each CLI started at the root lists `.agents/skills` | unassigned |

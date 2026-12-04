# Faro status

## Next

Order agreed with the owner 2026-12-02; each item is one OpenSpec change.
2. **Notifications on the host** (FR-68, A-10): the Notifier port is built; kill metric 2026-12-16: a real gate reaches the owner and `faro gate answer` works; record it here.
3. **Read-only UI** under `/ui/` (built 2026-12-03): verify on the host through HQ.
   - Compact screen, quiet pass (2026-12-03). Check: one-line header, "as of" never future, `$0.00`; a pending hostres request logs nothing, one WARN after 15 min.
4. **Operator maintenance trigger** (FR-82, FR-83; code lands): `faro maintenance gc|backup` posts the trigger, waits and exits on the result; the daemon runs it and checks a backup restores. Kill metric by the checkpoint, 2026-12-10: a systemd user timer on the host runs both, each exits 0, `faro health` shows both times and a copy restores. Otherwise revert the executors and keep backups as an Ansible `sqlite3 .backup` job. The Ansible timer is the host step; record it here.
5. **Data-only work types** (A-1, A-2, A-4–A-7, A-11): a second work type touches only config, contracts, a role and tests (FR-13); the owner approved one schema break (2026-12-02). Six changes, checkpoint 2026-12-23, kill metric: C1–C3 merged and a real research task delivered on an epoch-2 database.
   - C1–C3 done 2026-12-03 (escalation, rollback and scheduler deleted; schema epoch 2 with reference rows and a forward migration runner, host cutover done; result schemas named by the declaration, agent-text rule on the decoded value). A-1, A-2, A-5, K-12 closed.
   - The input event for the operator's maintenance trigger (FR-82 residual) is a new event kind, so after C2 it is a reference row and lands with a later change, no DDL.
   - C4 done (2026-12-03): declaration v2 with declared stage needs (capacity and image config rows, a repo lease on any kind, `input_from`, guidance in the job; `rw`/`rw-main` declarable, refused as not yet built), research v5, subset permissions (A-4, A-6, A-8, F7, K-144, K-145). Spec, contracts and acceptance tests written 2026-12-03; code landed 2026-12-03 (`declaration-v2` `68a1479`..`80981ec`), K-130's workspace half moved to worker/prepare, K-144/K-145 closed. Review 1: gate red (doccheck; four tests asserted pre-C4 behaviour), fixed by the round-2 tests and spec. After cutover pre-C4 history is unreadable (`faro task show` refuses it; each start logs one `worker_manifest_repair_failed` per old run), as ADR 0028 accepts. Not yet done: host cutover and its record here.
   - C5 done 2026-12-04: preview `status`/`gaps` (intake `409 work_type_preview`, health and `/ui/` list previews), `dev.repo-lite` loads as a preview, configured images probed at start, `--pull=never`. A-11 closed. Host check: `faro health` lists `dev.repo-lite`.
   - C6 (`port-level-delivery-result`) landed 2026-12-04: typed outcome, declared rejections, stored `faro/delivery.v2`; `delivery.v1` history stays valid (X-57). `make check` green x3. Not done: a real task delivered on the host.
6. **`dev.repo-lite`** (branch, `make check`, human merge); then ops and the integrated kill matrix.
   - **Host step** (Ansible, before `dev.repo-lite` serves active): `[capacity.agent-build]`; `[capacity.check]` with `mem_mib` at least `scratch_mib + 512`; a `live_path` git checkout on every repo the owner develops through Faro (a repo without one is no dev target); an agent-skills pin whose commit has a dev role manifest.
   - E1 done 2026-12-04 (`dev-prerequisites`, `gc-hardening`): GC selects from the database, walks by fd from its own root without following links, removes 0555 trees, continues and counts each failure (K-134, K-155..K-161); reference rows register after startup checks, before recovery (K-137).
   - E3 (`writable-workspace`) code landed 2026-12-04: `rw`/`rw-main` built (loader pairing, rw Prepare, the rw mount plan, the Claude runner's rw flags, the published job's dev block and prompt). Review round 2 (2026-12-04) fixed round 1's eight blocking defects. `dev.repo-lite` keeps only its remaining three gaps. `make check` is green except `TestServeStartsAnActiveRwMainType`, a wrong test that hardcodes the pre-bump version 1 (reported, not fixed here). Not done: a real `rw` task on the host (X-59).
   - E4 (`harvest-to-out-ref`) code landed 2026-12-04; round 2 fixed review 1's ten blocking defects. Review 2 found K-173..K-178 (doccheck R21; tests Claude Opus, code Claude Sonnet, review Codex); a fix pass (2026-12-04) closed them and K-140. `make check` green x3. K-180..K-182 stay open. X-60 still not verified (needs a real `rw` task on the host).
   - E5 (`check-stage`) code landed 2026-12-04: kind `check` built (`worker.Sandbox`, its container and exec, its failure gate). `dev.repo-lite` v4, gap `local-branch-delivery` alone. Review 1 found eight blocking defects; a fix pass (2026-12-04) closed seven (the payload wires the placement-verified runtime to both `AgentRuntime` and `Sandbox`; a podman exec exit of 126 or 127 is `spawn_error`; a stored check result is strict-decoded before it is held; the gate question reads a `json.Number` exit code; startup passes a check stage's own schema to `CheckStage`; `ResolveCheck` publishes `dev.toolchain` and `dev.protected`; tini supervises the check container). K-188 records the eighth (teardown confirmation). `make check` green x3. Not done: a real check on the host.
   - E6 (`local-branch-delivery`) code landed 2026-12-04: a `local-branch` Deliverer creates `faro/<seq>-<id tail>` at the checked commit in the repo's `live_path`, create-only, with intent, a probe and `rejected(branch_exists)`; its detail names the commit's `Faro-Sensitive` paths. `CheckRepo` lets a Deliverer refuse a leasable repo with no local clone at startup, before the database opens. `dev.repo-lite` v5 ships `active` with no gap. `make check` green x3. K-189..K-191 record the accepted residuals. Not done: a real `dev.repo-lite` task delivered on the host.
7. **Cleanup:** recorded captures for hostres events and the CLI stream (test half); K-98 (typed turn-end outcome, container probe `absent|present|unknown`); deletions: vendored hostres schemas and `PIN.json`, Faro's own hostres HTTP client if it fits.
8. **Not built, later changes:** drain (`pause` level 2) before a planned restart; `superseded` and `faro task resubmit`; the `cli_untested_version` alert (K-65); GC trimming run dirs after `run_dir_retention_days` and removing `deliveries/<hex>` once its task ends (FR-83).
9. **Acceptance READMEs** still point at retired refs (doccheck warns); the acceptance author drops them.
10. **Simplification review** (owner baseline 2026-12-04): `simplify-containers` code landed — a container gets Podman's default rootless network, not `--network none`, the model-proxy CONNECT bridge or its socket; `web` is a declared permission, pre-approving a declaring stage's own web tools, closing A-8; `Close` and the startup sweep act on the container's own name alone, no label; a refused stream line is skipped with a WARN unless it leniently reads as a `result`. K-88, K-114, K-185 closed. Build, vet, the full test suite, doccheck and the contract/sqlc drift checks are green; golangci-lint and go-arch-lint still need a run (sandboxed session, no binary-execution approval). The agent image drops `socat` and its entrypoint script; Ansible rebuilds it. Not done: a real task exercising the default network on the host; the checkpoint, pending `simplify-harvest` and `simplify-paths-and-gc`.

Phase exit met 2026-12-03: research delivered for hostres, video-studio (`352a8c6`, `a8da2a8`) and faro, the last surviving `kill -9` of `faro serve` (task `01a238d9-8ca3-7323-8f0b-2cdcae549054`, `6f1c4cd`).

**Architecture debt** (review 2026-12-02 at f31cf0b; fix with the item that touches it):
- **A-3** (high, code lands): podman hard-coded `claude` → a per-route Runner port selects it; close with item 4.
- **A-4** (high): stage kind decides the resource model (execute: slot and route, no repo lease; deliver: the reverse), so an agent stage needing a repo lease (`dev.repo-lite`) cannot be declared → declared resource needs per stage.
- **A-6** (high): stage guidance is a Go map keyed by (work type, version, stage), so a declaration bump fails Prepare until a new binary → guidance in the declaration.
- **A-7** (high): `delivery.v1` is git/vault-shaped with rejections validated in core; the vault adapter decodes only research; startup does not check that a target accepts the source contract → port-level delivery result, startup compatibility check.
- **A-9** (medium): the retry ladder (failure class → action) is a switch in core; config holds only numbers → ladder as config data.
- **A-10** (medium, code lands): the notifier was wired to Discord in `notify`/engine → a Notifier port now owns it; close with item 2's run.
- **A-11** closed C5 (2026-12-03): the vocabulary test now scans `worker` and forbids every shipped declaration's own name, alias, delivery target and leased repo id (`acceptance/boundary/worktype_vocabulary_test.go`), the conformance kits `worker/delivertest` and `worker/runnertest` exempt; fixed the two hits it found (`worker/prepare/checkout.go`'s generic nullable-member backfill, two `resultschema` comments).
- Keep: single-writer pure core, the 3-method broker port behind a Journal, the opaque deliverer registry with startup validation, sha-pinned runtime declarations, schema-annotation tables, the DDL enum marker test, fail-closed lookups.

## Known defects
- **K-189** (low, owner baseline): a local-branch push runs the receiving clone's own git config; that clone is the owner's own and trusted.
- **K-190** (low): a rework that records a new commit for the same task (E7) meets its own earlier `local-branch` branch as `rejected(branch_exists)`.
- **K-191** (low): `/ui/` does not show a delivery's detail; `faro task show` does.
- **K-198** (low): GC never removes a workspace recorded under a pre-branch, symlinked root; it leaks, safely.
- **K-197** (low): a crash between `MkdirTemp` and its record leaves an unmarked temp dir GC never collects (`worker/prepare/temp.go:43-51`).
- **K-196** (low): a skipped stream line logs one WARN with no cap; a line over 1 MiB logs `refused` (`adapters/claudecli/stream.go`).
- **K-195** (low): startup fails closed when the sweep cannot read a container's run or `podman ps` fails (`adapters/podman/sweep.go:19-39`, `worker/startup.go:83-89`).
- **K-194** (low): `ResolveCheck` publishes `dev.toolchain` even when the check stage names its own image (`worker/prepare/dev.go:105-107`).
- **K-193** (low): a check run records `running_s = 0`, since it has no invocations.
- **K-192** (low): a failed check's gate can only retry the check on the same commit, not back to `implement` (`core/task/apply.go` `gateResumeStage`); cancel and resubmit until E7 rework.
- **K-188** (low): a check's `RunCommand` discards a teardown error after a command exits or times out, and `closeStaleContainer` skips a check container because it requires an agent spec; a dead payload or a Podman removal refusal can leave the run reported over while its container still exists.
- **K-186** (low): a check's decoded secret reaches `log_tail`, its gate and notification, unscanned.
- **K-187** (low): the wall budget can end a slow Prepare's check `budget_exhausted` past `timeout_s`.
- **K-182** (low): a refusal path over 512 characters breaks the end report's contract; collection records `protocol_error`.
- **K-168** (low): `pinRwMain` leaves its private refs on a failed Prepare (a missing `base_branch`) until the next startup sweep; a successful rw Prepare drops an unsuffixed pin it never made; with no `base_branch` it fetches main twice, so an owner push between the fetches can split pin and checkout.
- **K-169** (low): a writable checkout's `.faro-owner` marker sits inside the rw mount; an agent cleaning untracked files deletes it and GC skips the expired clone.
- **K-170** (low): an rw-main run ignores the repo contract's `temp_root` (`ChooseTempRoot` returns early).
- **K-171** (low): the rw prompt's Repositories line labels a checkout taken from a `base_branch` or an earlier output as on the main branch.
- **K-172** (low): a daemon killed between committing a run's failed or stopped end and `deleteOutRefs` removing its out ref leaves the ref until the task closes and GC's own sweep prunes it.
- **K-167** (low, docs): a changed config plus an occupied HTTP port commits `config.applied` before the bind fails; the `serve` comment overpromises.
- **K-162** (low): a daemon stopped between unlinking a workspace's `.faro-owner` and its directory leaves it unmarked; GC then skips it.
- **K-163** (low): `removals_failed` counts raw logs singly, a tree once (its first error logged); unrecorded invocations' logs stay until run dirs are trimmed.
- **K-146** (low): serve's image probe (`podman image exists`, `adapters/podman/images.go`) has no timeout; a wedged rootless podman hangs startup.
- **K-147** (low, dev hosts): the image check is not gated on a built systemd port like the hostres check; serving on macOS with `[images.*]` is refused.
- **K-148** (low, before the next repo-contract version): `backfillNullableMembers` (`worker/prepare/checkout.go`) nulls every pointer member, including a future non-nullable one.
- **K-130** (low, before item 6): `worker` is over 2,000 lines; C4 moved its workspace half to worker/prepare, which copied `worker`'s run-file helpers (atomic write, `runGit`) and exports 11 extra names; the exec half gives the helpers one owner.
- **K-141** (low): the generated envelope validator in `core/task` emits its bounds (4000, 64, 200) as literals rather than reading `contracts/result-envelope.v1.json`. An edited bound splits worker and core, and `make contracts` drift cannot see it (INV-5).
- **K-142** (low, nits): `resultschema` refuses `const`, which the design profile lists; the key rule exists a fourth time in `resultschema` (see K-139); the `question` carve-out applies at any depth while the envelope checks read only the root.
- **K-138** (low): `store.Migrate` relies on `OpenWriter`'s immutable read for the epoch mark; an epoch-1 file whose state sits only in an uncheckpointed WAL passes it and is then refused as "fingerprint is no prefix", not naming the runbook, after its sidecars changed. No data lost; fix: check the mark in `Migrate` too.
- **K-139** (low, simplification): the key rule is copied in `core/ops`, `core/queue`, `core/graph`, `core/task`, `engine`, `config` and `internal/contractgen`.
- **K-136** (low): `/ui/` shows a null `cost_usd` as `$0.00` (`ui/format.go`).
- **K-135** (low): a backup killed mid `VACUUM INTO` leaves `.faro-backup.tmp-<ns>` in `backup_dir` forever.
- **K-132** (low): after a broker history regression an in-flight heartbeat is not cancelled; a halt racing `keepSession` can still send one heartbeat or save one session (`adapters/hostres/sessions.go`).
- **K-133** (low): after a halt each watched lease's poller logs `hostres_watch_failed` every 8 s until restart; `hold`'s refusal should surface as `errHalted`.
- **K-129** (low, docs): agent-turns FR-28 still names `RuntimeEnv` and says only the container adds `PWD`/`CLAUDE_CONFIG_DIR`.
- **K-127** (low): a failed `/ui/` per-task read names no task and drops a waiting run's row.
- **K-117** (low): a render or `Submit` error after a notification's claim leaves the row `dispatched` until restart (`dispatch/notifications.go`); health counts only `pending`.
- **K-119** (low): SIGTERM during a webhook POST cancels it; an accepted message is resent after restart (X-54 on stop too). Fix: `context.WithoutCancel` bounded by `http_s`.
- **K-120** (low): health `oldest_pending_s` counts from the retry row's `created_at`, not the first attempt; `last_error` still shows the failure.
- **K-121** (low): a gate notification retried after the gate closed still shows answer commands; `faro gate answer` refuses visibly.
- **K-123** (low, design): rate-limited rows queue and never coalesce (one per template per `per_kind_min_interval_s`); sustained broker warnings or a flapping alert arrive hours late. Coalesce if seen.
- **K-112** (low): `refreshTranscript` (`worker/collect.go`) trusts only the job's session, so a run that fell back to a fresh session drops its transcript pointer (the file stays under `<run dir>/cli`).
- **K-113** (low): `adapters/claudecli` decides the session fallback by `Attempt > 1`, not by the session's origin; an attempt-1 repair whose transcript vanished ends `protocol_error`. A fix also changes the fake runner in `worker/runnertest`, which copies the `Attempt > 1` rule.
- **K-115** (low): a repair that falls back to a fresh session is recorded `initial` (`worker/exec.go`), so the one-repair stop does not hold until the wall budget.
- **K-110** (low): `yamlDoubleQuoted` (`adapters/vault/note.go`) escapes C0 and DEL but writes C1 controls, U+2028/U+2029 and U+FEFF raw. Such a title makes front matter strict YAML parsers reject. Fix: escape every rune with `!unicode.IsPrint(r)` as `\uXXXX`.
- **Pilot cursor initialization** (nonblocking): a broker restart between the first health and metrics reads can pair the old instance with the new event head, so the first subscription resets and replays from zero.
- **K-98** (medium): turn end is classified through the error tree (`worker/exec.go`, `adapters/podman/podman.go`, `adapters/podman/turn.go`, `cmd/faro/payload.go`), not one typed outcome. A clean cancel during podman info/rm/create exits `worker_exec_failed`; a failed teardown can mislabel the primary error.
- **K-107** (low): a push refused with no porcelain ref line is treated as ambiguous, so the vault adapter probes, recommits and ends `rejected(push_raced)` after 4 attempts instead of `push_refused`. Fails closed; the failure gate shows the wrong cause.
- **K-108** (low): the vault adapter returns local IO faults (a corrupt `intent.json`, a full disk) as an error, which the port reserves for the context ending; the run ends `lost` with a per-run signature and the breaker never trips. Return them as `failed(spawn_error)`.
- **Upgrade path not built** (medium): C2's forward migration runner can now upgrade a non-empty database (a restore-checked copy before each pending migration); still missing is a drain for the daemon process itself, see Next 7 and Next 8's `pause` level 2. Until then, replace the daemon only when no run is `starting` or `running`.
- **Slice-name inference** (low, open dependency): the hostres adapter infers the lease of an `enforcement_error` from the slice name (`adapters/hostres/events.go`); it drops that once hostres puts `lease_id` on the event.
- **K-100** (low): `roles.InstallSkills` with an empty destination targets the working directory (`roles/skills.go`); production always passes an absolute path.
- **Alerts never cleared** (minor): nothing clears `broker_contract`, so health stays yellow after one (a history regression stays alerted until the operator recovers); `broker_session_lost` is declared and never raised. Goes with Next 5.
- **Spec gaps** (low; code and tests still pin each; add with the next change to that capability): run-isolation: no new privileges, containers named by run id and removed before start; crash-recovery: a launcher refusal of a `held` reservation waits 30 s for the loss, a failed unit stays loaded for `GetUnit`, the full refused-report list, a run's commands dispatch in `seq` (`stop_job` exempt); lease-reconciliation: a refused release is retried, a `draining` lease is polled until terminal, imported warnings open no alert; store-and-startup: derived-id bytes (SHA-256 of the 16 UUID bytes, then the cursor as big-endian uint64); gates: a `system` answer needs the default at or after the deadline; work types: terminal outcomes equal reachable end outcomes; queue: the watched set is a reference plus an unsettled observation; INV-4: no lone surrogates, limits only lowered; the config selector may name tools; other over-budget answers are `internal`; off Linux `faro serve` serves intake and reads only; the worker in the unit owns watchdogs and raw streams. Also: a `starting` deliver takes `stopping(cancel)` plus `stop_job`, a `running`/`stopping` deliver takes `pending_intent = cancel` (task-lifecycle); the transition guards pinned by `TestTransitionTable` (admitted needs `ts ≥ retry_after` and a route for execute; `ended(stopped)` needs `stop_cause = cancel`; claims only from `queued` at `current_stage`).
- **K-14** (minor, tooling): doccheck misses a split reference under three-digit numbered lists and rejects literal Markdown link delimiters in prose.
- **K-18** (minor, tests): killing the test process can orphan its slots daemon (no parent-death signal).
- **K-31** (minor, tooling): go-arch-lint deep scanning is off for `engine`, `dispatch`, `adapterHostres` and `worker` (`.go-arch-lint.yml`); archcheck still applies.
- **K-36** (minor): the writer accepts a stop's `stage_run.started` naming no reference while the run's request is unanswered (`engine/transitions.go`), against G-2b; an acceptance test expects it. Fix in an acceptance run.
- **K-43** (minor): a repo contract's `env` is schema-checked only and never reaches the run (`worker/prepare/checkout.go`).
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
- **K-126** (low): `engine.accountHolders` and `core/queue`'s `collectHolders` count holders twice; they can diverge.

Closed as won't fix: K-30 (stale), K-70, K-71, K-80, K-84 and K-85 (outside the single-user threat model; the copy goes with Next 5), K-77 (pin cleanup is worded best effort).

## Not verified
`make check` runs the daemon with temporary SQLite databases and Git repositories, fake D-Bus, Podman and process ports, and on Linux a private slots broker built from the pinned module. It runs without `realproc`.


| Behaviour | What proves it | Owner |
|---|---|---|
| Restart and `kill -9` recovery with real units | G-1a–G-1d, G-1g–G-1i, G-2, G-2b–G-2e, G-2g, L-2 on the host | kill matrix |
| Container isolation, read-only mounts, restricted model egress, lease loss, stop and OOM on the host | `go test -tags realproc ./acceptance/step10` on the host; L-1, L-3b, L-5–L-7, R-3; a real stop and an OOM settle without swap or orphans | kill matrix |
| Claude runner beyond the happy path: transcript offsets, cumulative cost across a resume, `transient` shapes, a rejected seven-day window, watchdog signals in a real unit | recorded captures replayed; a resumed real task | Runner port |
| Repo checkout edges: concurrent fetches of one clone, a clone missing on first use, a fetch failing other than by its time limit, a contract that is not a regular file | acceptance cases over Prepare with temporary repositories | acceptance author |
| Vault delivery | a real `second-brain` push; G-3, G-3b, G-3d, G-3e and G-1e pass in `TestVaultPassesTheDelivererSuite` against a bare remote; G-3f only with the memory Deliverer; G-3c and G-3g have no test | kill matrix |
| Notifications and gate answers | the Notifier port lands (step4/step6/daemon green); must still deliver on the host (Next 2) | ops |
| Maintenance, health and alerts | R-4, R-5, R-7; a backup restored with integrity and event-count checks | ops |
| Read API and CLI over many real runs | the 7 reads and the CLI on a populated database; R-1 | ops |
| Integrated kill matrix | every scenario rerun on the host | kill matrix |
| Exit gate and the read-only UI (built 2026-12-03, not host-verified) | three real research tasks through delivery, one with a daemon restart, shown in the UI | after Next 5 |
| The harvest's secret scan (X-60) | a real `rw` task harvested and scanned on the host; transformed, split or unmatched secrets pass by design | dev.repo-lite |
| Decision-gate deadline overflow (checked addition, no test) | a decision-gate case in `acceptance/step3/review0007_test.go` | acceptance author |
| A real check, its entrypoint override, rootless Podman on the host | a real check task on the host | dev.repo-lite |
| Local-branch delivery on a real clone | a real `dev.repo-lite` task on doccheck ends `checked` with its branch in `~/dev/doccheck` | dev.repo-lite |

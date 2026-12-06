# Faro status

## Next

Order agreed with the owner 2026-12-05; each is one OpenSpec change unless it says otherwise.
1. **Deploy decoupling:** done 2026-12-05 (v0.20.0; `docs/deploy.md`).
2. **Task-end notifications:** done 2026-12-05 (v0.21.0).
3. **Notifications on the host:** done 2026-12-05 (#168, #189, #226).
4. **UI redesign** (owner 2026-12-05, plan: task #89): S1 pipeline reads landed (v0.22.0); S2 screen without per-task reads, S3 live fragment with one first-party `faro.js` (`script-src 'self'`, refresh 10 s and on focus, sortable tables, stale banner), S5 Variant B pipeline lanes with a counter strip and S4 task page (K-191, K-210, K-211 closed) landed; Pipelines page (task 595, v0.27.0) host-verified; Now as an aligned sortable table (task 643) landed, not yet host-verified; fit-one-screen (task 930: fixed column widths, ellipsis titles, `faro/<seq>` and `note #<seq>` refs, chips for any windows) landed incl. Pipelines and task History tables and wrapping model/account cells, layout pinned through the stylesheet only, no browser shot yet; then HQ (three routes, iframe `allow-scripts`) and gate answers from the UI (option buttons, actor from Access, CSRF-safe write). Same refresh for hostres-ui.
5. **`dev.repo`, minimal first** (owner 2026-12-05): bounded edges, review input, protected outputs, `dev.repo` v1 (tests, implement, check, review, local-branch); landed 2026-12-05 (v0.24.0); host step: roles, bridges, routing. Kill metric by 2026-12-19: three real tasks end `checked`, each with at most one gate and no manual git, else keep `dev.repo-lite`. Later: `integrate`, `remote-main`, per-repo `merge`, second Runner.
6. **Backlog, dependencies and chains** (design with the owner first, together with item 5; owner 2026-12-05):
   - **Backlog and navigation landed** (task 979, not host-verified): `release:false` holds a task in `backlog`; `faro task release|label|priority|archive`, one-line filtered `faro task list`, `faro ready`, `faro attention`, `#seq` for an id (`faro events --task` included); the screen lists the backlog below Queue. Review round 1 (Codex) fixed: an old pin's auto-archive no longer stops scheduling, release honours `reject_if_paused`. Kill metric: "what needs me", "backlog for repo X" and "find the task about Y" print at most ~1,000 tokens over the host's real tasks; checkpoint 2026-12-12, else drop the line columns. Next: B2, a script that moves the Next and queue items in as held tasks (idempotency key `<source>:<item>`); parent filter waits for `depends_on`.
   - `depends_on` and a typed input "the result of task X" (a research result into a design brief, a design into a dev brief, a dev branch as `base_branch`).
   - Chains as data (research → design → dev → owner review gate → merge), started with one command; faro creates the next task when the previous one ends; gates where bad input is expensive.
   - A `plan` work type: an agent turns a goal into task specs with dependencies, faro validates them and opens an approval gate, then admits them.
   - Prior art (Temporal child workflows, Argo/Dagster artifact passing, Symphony) through a research task before the design.
7. **Code health pass** through faro itself, after item 5: `worker` size (K-130), the Known defects list, test layout.
8. **Operator maintenance trigger** (FR-82, FR-83; code lands): `faro maintenance gc|backup` posts the trigger, waits and exits on the result; the daemon runs it and checks a backup restores. Host step, kill metric by the checkpoint 2026-12-10: a systemd user timer on the host runs both, each exits 0, `faro health` shows both times and a copy restores; record it here. Otherwise revert the executors and keep backups as an Ansible `sqlite3 .backup` job.
9. **Cleanup:** recorded captures for hostres events and the CLI stream (test half); K-98 (typed turn-end outcome, container probe `absent|present|unknown`); deletions: vendored hostres schemas and `PIN.json`, Faro's own hostres HTTP client if it fits.
10. **Not built, later changes:** drain (`pause` level 2) before a planned restart; `superseded` and `faro task resubmit`; the `cli_untested_version` alert (K-65); GC trimming run dirs after `run_dir_retention_days` and removing `deliveries/<hex>` once its task ends (FR-83).
11. **Acceptance READMEs** still point at retired refs (doccheck warns); the acceptance author drops them.
12. **Private modules in dev containers** (owner 2026-12-05): read-only git credential, `GOPRIVATE`, one module cache per toolchain bounded by GC; closes K-200. Rounds 2 and 3 landed 2026-12-06 (K-194, K-212..K-215 closed): the cache trim runs in one exclusive window the scheduler's admission shares. Host step still open: token file, `[dev]`, `[images.go]` keys. Checkpoint 2026-12-12; kill 2026-12-19.
13. **Dev containers honour their lease size** (task #789, 2026-12-06): `HOSTRES_CPU`, the thread variables and each toolchain row's `thread_env` (Go: `GOMAXPROCS`, `GOFLAGS -p`) reach agent and check containers. Host step: the deployer adds `thread_env` to `[images.go]`; unverified on the host. Gap: a repo `[dev.check] env` setting `GOFLAGS` drops `-p`.
14. **Codex runner** (owner 2026-12-06, task #882): `adapters/codexcli`, an account per `CODEX_HOME`, limit failover to the next account then candidate, `CODEX_VERSION` 0.172.0 in the agent image; landed. Host step: `docs/deploy.md`.

Done 2026-12-03..05, v0.19.0: work types C1–C6, `dev.repo-lite` E1–E6; first real task delivered (doccheck K-1, `64b088f`); read-only `/ui/` on the host via HQ; research delivered for hostres, video-studio and faro.

**Architecture debt** (review 2026-12-02 at f31cf0b; fix with the item that touches it):
- **A-3** (high, code lands): podman hard-coded `claude` → a per-route Runner port selects it; close with item 4.
- **A-4** (high): stage kind decides the resource model (execute: slot and route, no repo lease; deliver: the reverse), so an agent stage needing a repo lease (`dev.repo-lite`) cannot be declared → declared resource needs per stage.
- **A-6** (high): stage guidance is a Go map keyed by (work type, version, stage), so a declaration bump fails Prepare until a new binary → guidance in the declaration.
- **A-7** (high): `delivery.v1` is git/vault-shaped with rejections validated in core; the vault adapter decodes only research; startup does not check that a target accepts the source contract → port-level delivery result, startup compatibility check.
- **A-9** (medium): the retry ladder (failure class → action) is a switch in core; config holds only numbers → ladder as config data.
- **A-10** (medium, code lands): the notifier was wired to Discord in `notify`/engine → a Notifier port now owns it; close with item 2's run.
- Keep: single-writer pure core, the 3-method broker port behind a Journal, the opaque deliverer registry with startup validation, sha-pinned runtime declarations, schema-annotation tables, the DDL enum marker test, fail-closed lookups.

## Known defects
- **K-209** (low): Recent and the failed count see only the 20 latest-submitted done and cancelled tasks until a closed-order read exists; Now can show one task twice within a single refresh, and a tab's refocus refresh can race its 10 s timer refresh.
- **K-206** (low): `/v1/queue` loads each task owning an active run in full, one query set per such task.
- **K-216** (low): insights still take a stage's running p50/p90 from stored `running_s`, so a check reads 0 s there; use `runSeconds`
- **K-218** (low): Codex gives no reset time in `exec --json`, so a limit on the last route gates as `protocol_error` instead of waiting.
- **K-219** (low): Codex failures are typed from the terminal message (`adapters/codexcli/classify.go`); a rewording leaves a limit `protocol_error`. `testdata/codex` and `CODEX_VERSION` are not recordings.
- **K-217** (low): a running task whose pin no longer decodes in full still fails the queue and task reads.
- **K-208** (low): `/v1/queue` decodes each queued pin's declaration twice, once for the scheduler snapshot and once for the summary builder.
- **K-202, K-203** (low, task-end notifications): a task whose only reported invocation cost is under 1e-30 renders `cost_usd` as a plain decimal over the strict decoder's 32-byte number limit (`dispatch/decimal.go`); the engine's formatter keeps such a value in exponent form. A host clock stepped back, then a cancel a second or more before the task's recorded creation, gives a negative `duration_s`, which `common.v1` refuses.
- **K-204, K-205** (low): reusing a former agent chat target inherits its rate-limit history and can clear its `notification_failed` alert on a send, since both key on the row's target. An upgraded legacy chat row's retry still queues with `sink` absent; the chat fallback routes it, but the row lacks the sink the command contract promises.
- **K-199, K-201** (low, deploy decoupling): the toolchain image verifies openspec's npm tarball against its publisher's sha512; npm still resolves openspec's dependencies fresh at every image build, unpinned. A work type that adds a role still needs an automation change: roles stay the owner's policy, not defaulted.
- **K-189** (low, owner baseline): a local-branch push runs the receiving clone's own git config; that clone is the owner's own and trusted.
- **K-190** (low): a rework that records a new commit for the same task (E7) meets its own earlier `local-branch` branch as `rejected(branch_exists)`.
- **K-198** (low): GC never removes a workspace recorded under a pre-branch, symlinked root; it leaks, safely.
- **K-197** (low): a crash between `MkdirTemp` and its record leaves an unmarked temp dir GC never collects (`worker/prepare/temp.go:43-51`).
- **K-196** (low): a skipped stream line logs one WARN with no cap; a line over 1 MiB logs `refused` (`adapters/claudecli/stream.go`).
- **K-195** (low): startup fails closed when the sweep cannot read a container's run or `podman ps` fails (`adapters/podman/sweep.go:19-39`, `worker/startup.go:83-89`).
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
- **K-162, K-163** (low): a daemon stopped between unlinking a workspace's `.faro-owner` and its directory leaves it unmarked; GC then skips it. `removals_failed` counts raw logs singly, a tree once (its first error logged); unrecorded invocations' logs stay until run dirs are trimmed.
- **K-146, K-147** (low, dev hosts): serve's image probe (`podman image exists`, `adapters/podman/images.go`) has no timeout; a wedged rootless podman hangs startup. The image check is not gated on a built systemd port like the hostres check; serving on macOS with `[images.*]` is refused.
- **K-148** (low, before the next repo-contract version): `backfillNullableMembers` (`worker/prepare/checkout.go`) nulls every pointer member, including a future non-nullable one.
- **K-130** (low, before item 6): `worker` is over 2,000 lines; C4 moved its workspace half to worker/prepare, which copied `worker`'s run-file helpers (atomic write, `runGit`) and exports 11 extra names; the exec half gives the helpers one owner.
- **K-141** (low): the generated envelope validator in `core/task` emits its bounds (4000, 64, 200) as literals rather than reading `contracts/result-envelope.v1.json`. An edited bound splits worker and core, and `make contracts` drift cannot see it (INV-5).
- **K-142** (low, nits): `resultschema` refuses `const`, which the design profile lists; the key rule exists a fourth time in `resultschema` (see K-139); the `question` carve-out applies at any depth while the envelope checks read only the root.
- **K-138** (low): `store.Migrate` relies on `OpenWriter`'s immutable read for the epoch mark; an epoch-1 file whose state sits only in an uncheckpointed WAL passes it and is then refused as "fingerprint is no prefix", not naming the runbook, after its sidecars changed. No data lost; fix: check the mark in `Migrate` too.
- **K-139** (low, simplification): the key rule is copied in `core/ops`, `core/queue`, `core/graph`, `core/task`, `engine`, `config` and `internal/contractgen`.
- **K-135** (low): a backup killed mid `VACUUM INTO` leaves `.faro-backup.tmp-<ns>` in `backup_dir` forever.
- **K-132, K-133** (low): after a broker history regression an in-flight heartbeat is not cancelled; a halt racing `keepSession` can still send one heartbeat or save one session (`adapters/hostres/sessions.go`). After a halt each watched lease's poller logs `hostres_watch_failed` every 8 s until restart; `hold`'s refusal should surface as `errHalted`.
- **K-129** (low, docs): agent-turns FR-28 still names `RuntimeEnv` and says only the container adds `PWD`/`CLAUDE_CONFIG_DIR`.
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
- **Spec gaps** (low; code and tests still pin each; add with the next change to that capability): run-isolation: no new privileges, containers named by run id and removed before start; crash-recovery: a launcher refusal of a `held` reservation waits 30 s for the loss, a failed unit stays loaded for `GetUnit`; lease-reconciliation: a refused release is retried, a `draining` lease is polled until terminal, imported warnings open no alert; store-and-startup: derived-id bytes (SHA-256 of the 16 UUID bytes, then the cursor as big-endian uint64); gates: a `system` answer needs the default at or after the deadline; work types: terminal outcomes equal reachable end outcomes; queue: the watched set is a reference plus an unsettled observation; INV-4: no lone surrogates, limits only lowered; off Linux `faro serve` serves intake and reads only; the worker in the unit owns watchdogs and raw streams. Also: a `starting` deliver takes `stopping(cancel)` plus `stop_job`, a `running`/`stopping` deliver takes `pending_intent = cancel` (task-lifecycle); the transition guards pinned by `TestTransitionTable`.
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
- **K-72, K-73** (low): early socket validation can mask lock contention; a NUL in the lock path yields an untyped error. With several bind callbacks, a later failure can leave an earlier listener open.
- **K-74, K-75, K-76** (medium): a clone configured with `fetch.bundleURI` can write `refs/bundles/*` during Prepare's fetch. A `git fetch` can outlive a daemon-only kill and write its pin after the next startup sweep. Two repo ids sharing one clone path collide on the run's pin ref.
- **K-82** (low, tests): `TestPrepareRetryUsesFreshCheckout/stale-registration` compares paths literally and fails on macOS; use a resolved `TMPDIR` such as `/private/tmp/<dir>`.
- **K-126** (low): `engine.accountHolders` and `core/queue`'s `collectHolders` count holders twice; they can diverge.

## Not verified
`make check` runs the daemon with temporary SQLite databases and Git repositories, fake D-Bus, Podman and process ports, and on Linux a private slots broker built from the pinned module. It runs without `realproc`.

| Behaviour | What proves it | Owner |
|---|---|---|
| Restart and `kill -9` recovery with real units | G-1a–G-1d, G-1g–G-1i, G-2, G-2b–G-2e, G-2g, L-2 on the host | kill matrix |
| Container isolation, read-only mounts, restricted model egress, lease loss, stop and OOM on the host | `go test -tags realproc ./acceptance/step10` on the host; L-1, L-3b, L-5–L-7, R-3; a real stop and an OOM settle without swap or orphans | kill matrix |
| Claude runner beyond the happy path: transcript offsets, cumulative cost across a resume, `transient` shapes, a rejected seven-day window, watchdog signals in a real unit | recorded captures replayed; a resumed real task | Runner port |
| Repo checkout edges: concurrent fetches of one clone, a clone missing on first use, a fetch failing other than by its time limit, a contract that is not a regular file | acceptance cases over Prepare with temporary repositories | acceptance author |
| A real Codex turn: flags, event shapes, limit and login messages, the rollout path, a login refresh in the mounted home | re-record `testdata/codex` and pin `CODEX_VERSION` with `go test -tags realproc ./acceptance/codex` and `CODEX_HOME` set | Next 13 |
| Vault delivery | a real `second-brain` push; G-3, G-3b, G-3d, G-3e and G-1e pass in `TestVaultPassesTheDelivererSuite` against a bare remote; G-3f only with the memory Deliverer; G-3c and G-3g have no test | kill matrix |
| Notifications and gate answers | the Notifier port lands (step4/step6/daemon green); must still deliver on the host | ops |
| A real task's end reaches Discord and the agent's webhook (Next 2's checkpoint, 2026-12-12) | code lands green (step4/step5/step6/daemon/boundary/declaration); a real `research` or `dev.repo-lite` task's end on the host | ops |
| Maintenance, health and alerts | R-4, R-5, R-7; a backup restored with integrity and event-count checks | ops |
| Read API and CLI over many real runs | the 7 reads and the CLI on a populated database; R-1 | ops |
| Integrated kill matrix | every scenario rerun on the host | kill matrix |
| Exit gate and the read-only UI (built 2026-12-03, not host-verified) | three real research tasks through delivery, one with a daemon restart, shown in the UI | after Next 5 |
| The harvest's secret scan (X-60) | a real `rw` task harvested and scanned on the host; transformed, split or unmatched secrets pass by design | dev.repo-lite |
| Decision-gate deadline overflow (checked addition, no test) | a decision-gate case in `acceptance/step3/review0007_test.go` | acceptance author |
| A real check, its entrypoint override, rootless Podman on the host | a real check task on the host | dev.repo-lite |
| Local-branch delivery on a real clone | a real `dev.repo-lite` task on doccheck ends `checked` with its branch in `~/dev/doccheck` | dev.repo-lite |
| A real `dev.repo` task: bounded loops, protected outputs, a read-only review, local-branch | three real tasks end `checked`, at most one gate, no manual git (kill metric, 2026-12-19); needs the host role bridges | Next 5 |
| A host-facts-only config renders and starts the release | the 2026-12-12 checkpoint: `faro config validate` accepts the rendered config before the host restart | Next 1 |
| `make check` green inside the Go toolchain container, private modules included | a `dev.repo-lite` task on faro itself; `-tags realproc`: `TestDeployerBuildsTheToolchainThatRunsFarosGate`, `TestRealprocPrivateModuleDownloadsWithTheReadCredential` (the owner's token file) | Next 1, 12 |
| S1 `ui-pipeline-reads`: `pipeline`, `closed_at`, `delivery_ref`, `running_s`, `usage` and `open_gate` text in `/v1/tasks` and `/v1/queue`, in constant store statements | a real `/v1/tasks` read on the host over its current tasks; the host is a read-only input to the coding run, so this is unverified here | Next 4 |
| S2/S3/S5 `ui-screen`: the redesigned owner screen, live region and `faro.js` | a sort surviving 3 refreshes and its third click restoring server order; a header sorting from the keyboard; a hidden tab making no request; refocus refreshing; a stopped daemon showing the stale banner; an expired Access session reading "signed out"; a browser refusing `sessionStorage` still refreshing; a screenshot at 1280 px and at 900 px in HQ | Next 4 |
| S4 `ui-task-page`: the redesigned `/ui/tasks/{id}`, a check's real run time, Recent's sort values | a real task's page at 375 px and 1280 px: a failed check's log, a gate's answer line copying, the history sorting, a check's minutes | Next 4 |
| Backlog and navigation (task 979): migration 0004 on the host's database, release re-pin, the 30-day auto-archive, the three one-line answers and the backlog section | a real held task released and run; `faro attention`, `faro ready --repo faro` and `faro task list --text <word>` over the real tasks within the token budget; the screen's backlog section opened across a refresh | Next 6 |
| `scripts/ui-shots.sh` and chromium in the Go toolchain image (task 924, built without a browser on its host) | `-tags realproc ./acceptance/uishots` in the rebuilt image, with `--network none`: nine PNGs of the exact viewport sizes in under 60 s, and one looked at | next toolchain deploy |

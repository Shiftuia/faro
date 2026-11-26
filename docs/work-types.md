# Work types

Status: proposed (step 04: review 0001 applied; step 05: review 0002 X-7, X-8, X-15). Declarations: `config/work-types/*.json` (Ф3, live) and `config/work-types/next/*.json` (later phases), valid against `contracts/work-type.v1.json` with the phase's vocabulary applied. Stage-run states and the retry ladder: [ADR-0001](adr/0001-faro-architecture.md) §5–§6. Task states and gates: [ADR-0002](adr/0002-task-store.md) §3–§4.

## 1. Shared vocabulary

### 1.1 Stage kinds (closed enum; a new kind needs code, §3)
| kind | phase | runs | result | interruptible |
|---|---|---|---|---|
| `execute` | Ф3 | agent with the stage permission | per type | yes |
| `deliver` | Ф3 | faro, as a unit under a `light` lease: vault lane (Ф5 none, Ф6 callback) | `delivery.v1`: `delivered \| rejected` (Ф5 `skipped`) | no |
| `plan` | Ф4 | agent, read-only | `plan.v1`: `ready \| blocked` | yes |
| `checks` | Ф4 | faro runs repo-contract `card` steps | `checks.v1`: `green \| red_in_diff \| red_outside_diff \| red_unattributed \| overrun \| infra` | yes |
| `review` | Ф4 | agent, read-only | `review.v1`: `pass \| fix \| escalate`, one answer per AC number | yes |
| `integrate` | Ф4 | faro: repo lease, already-on-main check, fresh merge, land steps, `push --porcelain` | `integration.v1`: `landed \| conflict \| red_* \| push_raced \| push_refused \| infra` (Ф5 check-only: `on_main \| not_on_main`; Ф6 multi: `partial`) | no |
| `deploy` | Ф4 | faro: repo-contract entrypoint, mode `deploy` or `rollback` | `deploy.v1`: `ok \| failed` (+ `skipped` when conditional) | no |
| `verify` | Ф4 | faro: revision proof or manual-action probe | `verify.v1`: `proven \| mismatch \| probe_failed` | no |

There is no `gate` stage kind: a human step is a gate target on an edge, and options whose resume is `declared` take their continuation from the edge's `then` (F-3). Interruptible: hold or cancel stops the run at once; otherwise it is recorded as a pending intent and applied at the stage boundary (F-9).

### 1.2 Workspace kinds, chosen by repo count
A declaration's `workspace` maps the task's repo count (0, 1, ≥ 2) to a kind; `null` means that count is rejected at intake (F-6, F-21). Kinds: Ф3 `dir` (empty run dir), `ro-main` (read-only worktree at a pinned `origin/main`), `ro-main-set`, `worktree` (branch from `origin/main`; Ф3 only for the vault lane); Ф5 `host-ro`, `none`; Ф6 `worktree-set`.

### 1.3 Permissions (per stage; effective = stage ∩ role ceiling)
| token | phase | allows | enforcement (ADR-0004 §7) |
|---|---|---|---|
| `ro` | Ф3 | read the workspace; tree, status and live checkouts unchanged afterwards (FR-58) | read-only tool allowlist; `ReadOnlyPaths=` |
| `web` | Ф3 | the CLI's web search and fetch tools | tool allowlist |
| `rw` | Ф4 | write and commit in the task's worktree(s) | `ReadWritePaths=` the worktree |
| `shims` | Ф5 | read-only host shims: `sql-ro`, `journalctl`, `systemctl show`, `docker ps/inspect` | shims on PATH |
| `none` | Ф6 | no file tools (JSON in, JSON out) | empty allowlist |

No agent stage ever gets push, deploy, docker mutations, sudo or writes to a live checkout: `InaccessiblePaths=/run/docker.sock`, a refusing `docker` shim, and the post-run checks.

### 1.4 Resource profiles (hostres lease per stage run, taken in Worker.Prepare)
| profile | phase | hostres class | cpu tokens / mem / gpu |
|---|---|---|---|
| `agent` | Ф3 | `work` | 1 / 3072 MiB / none |
| `light` | Ф3 | `work` | 1 / 512 MiB / none |
| `steps` | Ф4 | `work` | from each repo-contract step |
| `land` | Ф4 | `work` | from the repo-contract `land` steps |
| `deploy` | Ф4 | `prod` | from the repo-contract deploy entry |
| `micro` | Ф6 | caller's `prod` or `work` | 1 / 1024 MiB / none |

Every stage run, deliver included, holds one lease that declares its whole need: there are no child leases, so a stage or repo-contract step that may use the GPU declares `gpu: exclusive` up front (hostres X-4). `profile_key = faro:<repo|none>:<stage>[:<step>]`; `max_hold_s` from the wall budget or the step timeout. faro never asks for `interactive` and has no preemptible steps (GPU yield is deferred in hostres v1).

### 1.5 Common rules
- Loop limits (Ф4): review `fix` → execute ≤ 2; red in diff → execute ≤ 2; integrate `conflict` → execute ≤ 2; `push_raced` → integrate ≤ 3. The next one opens `loop_exhausted`. `push_refused` (server refusal) opens `failure` at once (F-11).
- Goal gates (Ф4): before `integrate`, the latest `checks` is green and the latest `review` is `pass`, on the tree being integrated.
- After `landed` no path leads to `plan`, `execute` or `review` for that repo: the loader rejects such a graph, and core refuses such a stage run at runtime (FR-61, F-7).
- An `execute` result `blocked` opens a `decision` gate; `no_change` is accepted only with `commit_policy = optional`.
- **Vault lane** (`deliver(vault)`, Ф3): under the `second-brain` repo lease, faro writes the agent's `document_md` with generated front-matter into a `second-brain` worktree, validates it against the repo contract's `vault` rules, commits and pushes (`--porcelain`); a non-fast-forward is retried 3 times inside the stage, then `rejected(push_raced)` (FR-65). The note path (`job.v1` `note_path`: notes dir, title slug, task seq) and its bytes, hence the blob id, are pure functions of the task and the source result. Before each push the worker writes `intent.json {ref, expected_old, commit, path, blob}`; after any ambiguous outcome the next attempt fetches first: the intent commit reachable, or the path holding this blob, is `delivered` with the original SHA (`recovered`); a path with another blob is `rejected(path_exists)` (FR-102, ADR-0001 §15).

## 2. Catalog
| type | phase | stages (→ edges in the declaration) | workspace by repo count (0 / 1 / ≥2) | gates | terminal outcomes |
|---|---|---|---|---|---|
| `research` | Ф3 | execute(`ro`, +`web`) → deliver(vault) | dir / ro-main / ro-main-set | decision, failure, dependency_failed | `done(delivered)` |
| `report` | Ф3 | execute(`ro`, +`web`, read API) → deliver(vault) | dir / ro-main / ro-main-set | as research | `done(delivered)` |
| `dev.repo` | Ф4 | plan? → execute → checks → review → integrate → deploy? → verify; rollback → verify_rollback on demand | — / worktree / — | + red_outside_diff, loop_exhausted, deploy_failed | `done(no_change \| landed \| deployed \| rolled_back)` |
| `adr` | Ф4 | execute (`docs/adr/**` only) → approval gate → integrate (docs-only if covered) | — / worktree / — | + approval, red_outside_diff | `done(landed)`, `failed(rejected)` |
| `host.inspect` | Ф5 | execute(`ro`+`shims`) → deliver(from task: vault or none) | host-ro / — / — | as research | `done(delivered \| answered)` |
| `host.change` | Ф5 | dev.repo in the IaC repo up to integrate → host_action gate (Dima applies `manual-action.v1`) → verify probe | — / worktree / — | + host_action | `done(applied)`, `failed(not_applied)` |
| `ops.deploy` | Ф5 | integrate (check-only: target SHA on `origin/main`) → deploy → verify; rollback on demand | — / none / — | failure, dependency_failed, deploy_failed | `done(deployed \| landed \| rolled_back)`, `failed(rejected)` |
| `dev.multi` | Ф6 | as dev.repo over all repos; integrate takes all repo leases in one writer transaction (canonical order) and pushes in the task's order; partial landing opens partial_land | — / — / worktree-set | + partial_land | `done(landed \| deployed \| rolled_back \| partially_landed)` |
| `micro` | Ф6 | execute(`none`, caller schema) → deliver(callback or none) | none / — / — | none: every failure is terminal | `done(answered)`, `failed(invalid_output)` |

Intake aliases: `research.repo` (one repo), `research.multi` (≥ 2), `research.web` (none, implies `web`) map to `research` (F-6). Required intake fields: `ops.deploy` needs `target_sha`, `host.inspect` needs `deliver`, `micro` needs `deadline` and `micro`.

Rollback (F-12): a `deploy_failed` gate's `rollback` option resumes at the declared `rollback` stage (kind deploy, mode rollback), then `verify_rollback` checks the previous revision. Proven → `done(rolled_back)` with `outcome.deployed = []`; mismatch → `failure`. Deploy, rollback and verify hold the target repo's lease, so one target changes serially. A deploy writes its probed predecessor to `intent.json` before the entrypoint and a retry probes before re-running; a rollback carries `expected_live` (the revision this task installed) and runs only if the target still runs it. A third revision (another task deployed meanwhile) is `failed(superseded)` → `deploy_failed`, never rolled back over (X-8).

## 3. Adding a work type
1. **Declaration only**, when existing stage kinds suffice: add `<name>.json` valid against `work-type.v1` with intake rules, workspace table, stages, edges (gate targets with `then` for declared options), loop limits and goal gates (Ф4), and terminal outcomes. The loader rejects unknown keys, unreachable stages, edges on outcomes the contract does not produce, missing edges, terminal outcomes that differ from the graph, a `landed` path to an agent stage, and duplicate alias names (FR-11–FR-13). A new output contract also needs its JSON Schema.
2. **Adapter**, when a new stage kind is needed: add the kind to the enum (`exhaustive` points at every switch) and implement:
   ```go
   type StageAdapter interface {
       Kind() contract.StageKind
       ValidateDecl(contract.StageDecl) error                             // load time, fail closed
       Prepare(ctx context.Context, j contract.Job) (Prepared, error)     // worker: workspace, run dir, prompt, lease (IO)
       Collect(ctx context.Context, p Prepared) (contract.StageResult, error) // typed result or typed failure
   }
   ```
   The adapter runs inside `worker`; it never touches the store or core (ADR-0001 §1, FR-14).
3. Every new type or kind names its kill metric and date in its spec-lite (NFR-10).

> Historical, not authoritative. Current: docs/SPEC.md §3 and docs/ARCHITECTURE.md §7.

# Work types

Status: proposed (step 06: Ф3 only). Declarations: `config/work-types/*.json`, valid against `contracts/work-type.v1.json`. Stage-run states and the retry ladder: [ADR-0001](adr/0001-faro-architecture.md) §5–§6. Task states and gates: [ADR-0002](adr/0002-task-store.md) §3–§4.

## 1. Shared vocabulary (Ф3)

### 1.1 Stage kinds (closed enum; a new kind needs code, §3)
| kind | runs | result | interruptible |
|---|---|---|---|
| `execute` | agent with the stage permission | per type (`result.research.v1`: `done \| blocked`) | yes |
| `deliver` | faro, as a unit under a `light` lease: the vault lane | `delivery.v1`: `delivered \| rejected` | no (a waiting deliver is still cancelled at once) |

There is no `gate` stage kind: a human step is a gate target on an edge (F-3); a resume runs the stage whose run opened the gate again.

### 1.2 Workspace kinds, chosen by repo count
A declaration's `workspace` maps the task's repo count (0, 1, ≥ 2) to a kind; `null` means that count is rejected at intake (F-6, F-21). `dir` (an empty dir), `ro-main` (read-only worktree at a pinned `origin/main`), `ro-main-set` (one per repo); `worktree` is the vault lane's deliver checkout. Every workspace is `workspace_root/<32 hex of the stage run>/`, removed by GC.

### 1.3 Permissions (per stage; effective = stage ∩ role ceiling)
| token | allows | enforcement (ADR-0004 §7) |
|---|---|---|
| `ro` | read the workspace; tree, status and live checkouts unchanged afterwards (FR-58) | read-only tool allowlist; `ReadOnlyPaths=` |
| `web` | the CLI's web search and fetch tools | tool allowlist |

No agent stage ever gets push, deploy, docker mutations, sudo or writes to a live checkout.

### 1.4 Resource profiles (one hostres lease per stage run, taken in Worker.Prepare)
| profile | hostres class | cpu tokens / mem / gpu |
|---|---|---|
| `agent` | `work` | 1 / 3072 MiB / none |
| `light` | `work` | 1 / 512 MiB / none |

The lease declares the whole need (no child leases); `max_hold_s` = the wall budget. faro never asks for `interactive`.

### 1.5 Vault lane (`deliver(vault)`)
Under the `second-brain` repo lease, the worker writes the execute result's `document_md` (carried in the job, copied by core from the stored result, so GC of the execute run dir cannot break a pending delivery, V-9) with generated front-matter into a `second-brain` worktree, validates it against the repo contract's `vault` rules, commits and pushes (`--porcelain`); a non-fast-forward is retried 3 times inside the stage, then `rejected(push_raced)` (FR-65). Core computes no path (G-14): the job carries `task_seq`, `title` and `created` (the task's creation time), and the worker builds `<notes_dir>/<created date>-<slug(title)>-<task_seq>.md` with `notes_dir` from `origin/main`'s `faro-contract.toml`; front-matter `created` is the same value, so a retry across midnight writes the same bytes. Before each push the worker writes `intent.json {ref, expected_old, commit, path, blob}` to the task's `delivery_dir` (one per logical delivery); a later attempt, even a new stage run after `notes_dir` changed, takes the path from it and never re-derives it (V-14). After any ambiguous outcome the next attempt fetches first: the intent commit reachable, or the path holding this blob, is `delivered` with the original SHA (`recovered`); a path with another blob is `rejected(path_exists)` (FR-102, ADR-0001 §13).

## 2. Catalog (Ф3)
| type | stages (→ edges) | workspace by repo count (0 / 1 / ≥2) | gates | terminal outcomes |
|---|---|---|---|---|
| `research` | execute(`ro`, +`web`) → deliver(vault); execute `blocked` → decision; deliver `rejected` → failure | dir / ro-main / ro-main-set | decision, failure | `done(delivered)` |

Intake aliases: `research.repo` (one repo), `research.multi` (≥ 2), `research.web` (none, implies `web`) map to `research` (F-6).

## 3. Adding a work type
1. **Declaration only**, when existing stage kinds suffice: add `<name>.json` valid against `work-type.v1`. The loader rejects unknown keys, unreachable stages, edges on outcomes the contract does not produce, missing edges, terminal outcomes that differ from the graph, and duplicate alias names (FR-11–FR-13). A new output contract also needs its JSON Schema.
2. **Adapter**, when a new stage kind is needed: add the kind to the enum (`exhaustive` points at every switch) and implement:
   ```go
   type StageAdapter interface {
       Kind() contract.StageKind
       ValidateDecl(contract.StageDecl) error                                // load time, fail closed
       Prepare(ctx context.Context, j contract.Job) (Prepared, error)        // worker: workspace, run dir, prompt, lease (IO)
       Collect(ctx context.Context, p Prepared) (contract.StageResult, error) // typed result or typed failure
   }
   ```
   The adapter runs inside `worker`; it never touches the store or core (ADR-0001 §1, FR-14).
3. Every new type or kind names its kill metric and date in its spec-lite (NFR-10).

## Later (designed by their phase)
| phase | types | new stage kinds, workspaces, permissions, profiles |
|---|---|---|
| Ф4 | `dev.repo` (plan? → execute → checks → review → integrate → deploy? → verify; rollback on demand), `adr` (execute → approval → integrate docs-only), `report` (research with read access to faro's API) | `plan`, `checks`, `review`, `integrate`, `deploy`, `verify`; `worktree` for agents; `rw`; `steps`, `land`, `deploy` (class `prod`) profiles; loop limits and goal gates; landed is final for agents (FR-61); deploy serial per target with the G-7 rules (ADR-0001 §Later) |
| Ф5 | `host.inspect`, `host.change` (manual action, `host_action` gate), `ops.deploy` | `host-ro`, `none` workspaces; `shims` |
| Ф6 | `micro` (caller schema, callback), `dev.multi` (all repo leases in one transaction, `partial_land`) | `worktree-set`; `none` permission; `micro` profile |

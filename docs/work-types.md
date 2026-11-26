# Work types

Status: proposed (step 01). Source: plan §5.4 and §5.8. Stage-run states and the retry ladder: [ADR-0001](adr/0001-faro-architecture.md) §5–§6. Task states and gate kinds: [ADR-0002](adr/0002-task-store.md) §3–§4. Step 02 turns this catalog into `contracts/work-type.v1.json` plus one declaration file per type.

## 1. Shared vocabulary

### 1.1 Stage kinds (closed enum; a new kind needs code, §3)
| kind | runs | result |
|---|---|---|
| `plan` | agent, read-only, refines the brief | `plan.v1`: plan, files, tests, risks, acceptance, proposed tier, questions |
| `execute` | agent with the stage permission | per type (below) |
| `checks` | faro runs repo-contract `card` steps | `checks.v1`: per step `green \| red \| overrun \| infra`, JUnit summary, attribution `in_diff \| outside_diff \| unattributed` |
| `review` | agent, read-only | `review.v1`: `pass \| fix \| escalate`, findings, one answer per `AC-n` with evidence |
| `gate` | a human | the chosen option (ADR-0002 §4) |
| `integrate` | faro: repo lease, fresh merge, `land` steps, `push --porcelain` | `integration.v1`: `landed \| conflict \| red \| push_rejected \| infra`, pushed SHA |
| `deploy` | faro: repo-contract deploy entrypoint | `deploy.v1`: `ok \| failed`, deployed revision |
| `verify` | faro: health probe + revision proof, or a declared probe | `verify.v1`: `proven \| mismatch \| probe_failed` |
| `deliver` | faro: vault lane, callback or none | `delivery.v1`: `delivered \| rejected`, target ref |

### 1.2 Workspace kinds
`worktree` (one repo, branch `faro/<task>` from `origin/main`) · `worktree-set` (several repos, same branch name) · `ro-main` (read-only worktree at a pinned `origin/main` SHA) · `ro-main-set` · `dir` (empty run dir) · `host-ro` (run dir plus read-only host shims) · `none`.

### 1.3 Permissions (per stage; effective = stage ∩ role ceiling)
| token | allows |
|---|---|
| `rw` | write and commit in the task's worktree(s) |
| `ro` | read the workspace; faro verifies tree and status unchanged afterwards (FR-58) |
| `web` | the CLI's web search and fetch tools |
| `shims` | read-only host shims: `sql-ro`, `journalctl`, `systemctl show`, `docker ps/inspect` |
| `none` | no file tools (JSON in, JSON out) |

No agent stage ever gets push, deploy, docker mutations, sudo or writes to a live checkout. Those are faro stages or human actions.

### 1.4 Resource profile classes (hostres lease per stage run)
| class | hostres class | cpu / mem / gpu | preemptible |
|---|---|---|---|
| `agent` | `work` | 1 token / 3 GiB / none | no |
| `steps` | `work` | from each repo-contract step (`cpu`, `mem`, `gpu`) | as the step declares |
| `land` | `work` | from the repo-contract `land` steps | no |
| `deploy` | `prod` | from the repo-contract deploy entry | no |
| `light` | `work` | 1 token / 512 MiB / none | no |
| `micro` | `prod` or `work` (caller's priority) | 1 token / 1 GiB / none | no |
| `none` | no lease | — | — |

### 1.5 Common rules
- Loop limits: review `fix` → `execute` at most 2 times; red-in-diff → `execute` at most 2 times; integrate `conflict` → `execute` at most 2 times. The next one opens `loop_exhausted`.
- Goal gates, which cannot be routed around: before `integrate`, the latest `checks` must be green **and** the latest `review` must be `pass` on the same tree SHA that is being integrated.
- After `integrate` returns `landed` for a repo, no edge leads back to `plan`, `execute` or `review` for it (FR-61). The loader rejects a declaration that breaks this.
- An `execute` result of `blocked` (typed question) opens a `decision` gate. A result of `no_change` is accepted only when `commit_policy = optional`; otherwise it opens `failure`.
- `checks` with `red_outside_diff` opens a `red_outside_diff` gate; `unattributed` goes back to `execute` with the log. Before any re-run, fresh `origin/main` is merged in (FR-53).
- **Vault lane** (`deliver(vault)`): faro writes the agent's document into a `second-brain` worktree, validates note front-matter (`type`, `status`, `review: unreviewed`, dates), commits, integrates docs-only under the `second-brain` repo lease (no test suite), and pushes (FR-65).

## 2. Catalog

### dev.repo (development in one repo) · Ф4
```mermaid
flowchart LR
  P[plan?] --> E[execute] --> C[checks]
  C -- green --> R[review]
  C -- red_in_diff / unattributed --> E
  C -- red_outside_diff --> G1{{gate}}
  R -- pass --> I[integrate]
  R -- fix --> E
  R -- escalate --> G2{{gate}}
  I -- landed --> D[deploy?] --> V[verify?] --> X((done))
  I -- conflict / red_in_diff --> E
  I -- push_rejected --> I
  D -- failed --> G3{{deploy_failed}}
```
| field | value |
|---|---|
| stages | `plan` if tier ≥ M or the task asks for it; `deploy` + `verify` if repo policy is `auto`, or `on-grant` with a grant |
| gates | goal gates (§1.5); `decision`, `red_outside_diff`, `loop_exhausted`, `failure`, `deploy_failed` |
| workspace | `worktree` |
| permissions | plan `ro`; execute `rw`; review `ro`; faro stages n/a |
| default role | execute `dev`; plan `dev`; review `architect-review` |
| resource profile | plan/execute/review `agent`; checks `steps`; integrate `land`; deploy `deploy`; verify `light` |
| output contract | `result.dev.v1`: `done \| blocked \| no_change`, summary, commits, evidence per `AC-n`, question+options+default when blocked |
| terminal outcomes | `done(landed \| deployed \| no_change)`, `failed`, `cancelled` |

### dev.multi (development across several repos) · Ф6
| field | value |
|---|---|
| stages | as `dev.repo` on every repo; one `review` over all diffs; `integrate` takes **all** repo leases in canonical order (sorted `repo_id`), runs `land` steps for every repo, then pushes in the task's declared compatibility order (expand → contract); `deploy?`/`verify?` per repo in the same order |
| gates | as `dev.repo`, plus `partial_land` when a later push fails after an earlier one landed |
| workspace | `worktree-set` |
| permissions | plan `ro`; execute `rw` (all repos of the task); review `ro` |
| default role | as `dev.repo` |
| resource profile | as `dev.repo`; `land` per repo |
| output contract | `result.dev.v1` with `commits` per repo |
| terminal outcomes | `done(landed \| deployed)`, `done(partially_landed)` after `accept_partial`, `failed`, `cancelled`; non-terminal task state `partially_landed` while the gate is open |

### research.repo / research.multi (read-only research in repos) · Ф3
| field | value |
|---|---|
| stages | `execute` → `deliver(vault)` |
| gates | `decision`, `failure` |
| workspace | `ro-main` / `ro-main-set` |
| permissions | execute `ro` (+ `web` if the task asks) |
| default role | `dev` |
| resource profile | execute `agent`; deliver `light` |
| output contract | `result.research.v1`: document (markdown), title, sources, findings, open questions |
| terminal outcomes | `done(delivered)`, `failed`, `cancelled` |

### research.web (no repo) · Ф3
| field | value |
|---|---|
| stages | `execute` → `deliver(vault)` |
| gates | `decision`, `failure` |
| workspace | `dir` |
| permissions | execute `web` |
| default role | `dev` until a research role exists (open question Q8) |
| resource profile | execute `agent`; deliver `light` |
| output contract | `result.research.v1` |
| terminal outcomes | `done(delivered)`, `failed`, `cancelled` |

### report · Ф3
| field | value |
|---|---|
| stages | `execute` → `deliver(vault)` |
| gates | `decision`, `failure` |
| workspace | `ro-main`, `ro-main-set` or `dir`, as the spec declares; plus read access to faro's own read API |
| permissions | execute `ro` (+ `web` if asked) |
| default role | `dev` |
| resource profile | execute `agent`; deliver `light` |
| output contract | `result.report.v1`: `result.research.v1` plus a typed `period` and `metrics[]` |
| terminal outcomes | `done(delivered)`, `failed`, `cancelled` |

### host.inspect (read-only host investigation) · Ф5
| field | value |
|---|---|
| stages | `execute` → `deliver(vault \| none)` |
| gates | `decision`, `failure` |
| workspace | `host-ro` |
| permissions | execute `ro` + `shims` |
| default role | `dev` |
| resource profile | execute `agent`; deliver `light` |
| output contract | `result.research.v1` |
| terminal outcomes | `done(delivered \| answered)`, `failed`, `cancelled` |

### host.change (host configuration through IaC) · Ф5
| field | value |
|---|---|
| stages | `dev.repo` in the IaC repo (automation) up to `integrate` → `gate(host_action)` → `verify` |
| gates | everything in `dev.repo`, plus `host_action` (actor `dima`) carrying `manual-action.v1`: command (e.g. `ansible-playbook … --tags …`), host, expected effect, verify probe |
| workspace | `worktree` (IaC repo) |
| permissions | as `dev.repo`; `verify` runs the declared probe through `shims` |
| default role | execute `dev`; review `architect-review` |
| resource profile | as `dev.repo`; verify `light` |
| output contract | `result.dev.v1` with a required `manual_action` (`manual-action.v1`) |
| terminal outcomes | `done(applied)`; `host_action = not_applied` → `failed(not_applied)`; probe mismatch → `failure` gate; `cancelled` |

### adr · Ф4
| field | value |
|---|---|
| stages | `execute` (writes one file under `docs/adr/`) → `gate(approval)` → `integrate` (docs-only if the repo contract's docs globs cover the diff, else full `land` steps) |
| gates | `approval` (actor `dima`; default `reject`); `failure` |
| workspace | `worktree`; diff limited to `docs/adr/**`, checked by faro |
| permissions | execute `rw` (path-limited) |
| default role | `dev` |
| resource profile | execute `agent`; integrate `land` or `light` |
| output contract | `result.adr.v1`: path, title, status, decision summary |
| terminal outcomes | `done(landed)`, `failed(rejected)`, `cancelled` |

### micro (small JSON jobs from other systems) · Ф6
| field | value |
|---|---|
| stages | `execute` → `deliver(callback \| none)`; the result is also readable by `GET /v1/tasks/{id}` |
| gates | none: the caller cannot answer gates, so every failure is terminal |
| workspace | `none` |
| permissions | execute `none` |
| default role | none, or the caller's registered role |
| resource profile | `micro` |
| output contract | the caller's registered schema `micro.<system>.<name>.vN` (validated like any contract) |
| terminal outcomes | `done(answered)`, `failed(deadline_exceeded \| invalid_output \| limit)`, `cancelled`; caller-supplied `deadline`, priority class and idempotency key |

### ops.deploy (deploy or redeploy only) · Ф5
| field | value |
|---|---|
| stages | `integrate` in check-only mode (target SHA must be on `origin/main`; no merge, no push) → `deploy` → `verify` |
| gates | `deploy_failed` (options rollback, retry, accept_landed), `failure` |
| workspace | `none` (faro uses the repo's live checkout through the contract entrypoint) |
| permissions | no agent stage |
| default role | none |
| resource profile | integrate `light`; deploy `deploy`; verify `light` |
| output contract | `deploy.v1` + `verify.v1` |
| terminal outcomes | `done(deployed)`, `failed`, `cancelled` |

## 3. Adding a work type
1. **Declaration only**, when existing stage kinds suffice: add `worktypes/<name>.json`, valid against `work-type.v1`, with name, version, stages (`kind`, permission, role, resource profile, output contract, loop limits), edges (`from`, `on` = a typed outcome value, `to` = stage or terminal outcome), goal gates and gate kinds. The loader rejects unknown keys, unreachable stages, edges on outcomes the contract does not define, missing terminal outcomes, and any path from a `landed` state back to an agent stage. A new output contract also needs its JSON Schema in `contracts/` (FR-11–FR-13).
2. **Adapter**, when a new stage kind is needed: add the kind to the stage-kind enum (`exhaustive` lint then points at every switch to update) and implement:
   ```go
   type StageAdapter interface {
       Kind() contract.StageKind
       ValidateDecl(contract.StageDecl) error                  // load time, fail closed
       BuildJob(contract.StageRunInput) (contract.Job, error)  // pure: inputs → job.v1
       Collect(contract.JobOutput) (contract.StageResult, error) // typed result or typed failure
   }
   ```
   The adapter runs inside `worker`; it never touches the store or core (ADR-0001 §1, FR-14).
3. Every new type or kind names its kill metric and date in its spec-lite (NFR-10).

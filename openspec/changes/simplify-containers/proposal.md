# Change: simplify-containers

## Why
The owner's baseline (2026-12-04): agents already run on the owner's single-user host with open internet, so Faro adds only the 80/20 (a container for file and resource isolation, a clean clone, a separate check of the agent's commit, gitleaks on commits, loud errors). The owner approved three cuts from the review of over-built defences:
- **Network (finding 1, delete).** `--network none`, the allowlisting CONNECT proxy on `<run dir>/model.sock`, the image's `socat` bridge and the denied web tools defend against an agent reaching the internet, which it does on the host anyway. They block research from the web and a check from downloading modules, and carry K-114 and X-49's residual. The stage `network` the check stage added only existed to switch `--network none` off.
- **Container ownership (finding 7, simplify).** The `deployment-id` file, the `faro.instance` and `faro.deployment` labels, the label-verified `Close` and the sweep by inspected labels defend against a name collision that UUIDv7 names make impossible. They carry K-88.
- **Strict stream lines (finding 8, simplify).** One non-JSON diagnostic line on the CLI's stdout forbids success, so a CLI upgrade could fail every run.

## What Changes
- **run-isolation**:
  - *One rootless container per agent run* is re-added as *One rootless container per run on the default network*: no `--network`, `--http-proxy=false`, model socket or proxy variable. Kept: `--cap-drop all`, `no-new-privileges`, `--read-only`, `--userns keep-id`, bounded tmpfs, the `:ro` checkout of an `ro` stage, `--pull=never`, digest pins and placement.
  - *The model proxy lives with its run* (X-49) is removed.
  - *What the harvest starts from* is re-added as *The harvest starts from Faro's own state*: `Close` is `podman rm -f --ignore faro-<hex>`, then `podman container exists` must exit 1.
  - New: *Stale containers removed at startup*, by name, from the database's run states, with residual X-61.
- **agent-turns**: FR-28 loses the proxy's `HTTPS_PROXY`; *Writable turns* deny no tool; *Strict stream lines* is re-added as *Only the terminal event is strict*.
- **work-types-and-roles**: research no longer says "no Internet access"; new *Web is a declared permission*.
- **Open changes edited in place**, since none is archived and each states behaviour this change removes:
  - `check-stage` loses *Stage network*, the network of *The dev.repo-lite preview* and *One container per check run*, and its copy of *One rootless container per agent run*.
  - `simplify-harvest` loses its copy of *One rootless container per agent run*: this change's re-added requirement carries its mount allowlist. Its FR-20 copy names no denied tool and no proxy.
  - `simplify-paths-and-gc` loses the *Startup sweeps* scenario.
- **Decisions**: ADR 0026 becomes "one rootless container per run, default network"; ADR 0018 drops the payload's proxy.
- **Contracts** (written with this change, regenerated with `make contracts`):
  - `common.v1`: `stage_network` goes; `permission` gains `web`.
  - `job.v1` and `work-type.v2`: `network` goes, with its loader rule.
  - `task-spec.v1`: `options.web` is accepted only when an agent stage declares `web`.
- **Declaration**: `dev.repo-lite` v4, unreleased, drops `network` from `implement` and `check`; its digest changes in place.
- **No DDL or migration.** No stored job or declaration holds `network`: only the never-run preview declared it.
- **Known defects**: K-88, K-114 and K-185 close.

## Decisions
- **Web is a permission like `ro` and `rw`.** A stage declares it within its role's ceiling. Its turns pass `--allowedTools WebSearch,WebFetch`, together with `rw`'s list when both apply. No turn passes `--disallowedTools`. Shipped research still declares only `ro`, so its digest stays.
- **`options.web` stays in `task-spec.v1`** so stored specs still decode. Intake accepts it only for a work type with an agent stage declaring `web`, and refuses it `option_not_allowed` otherwise. That is loud, and it never pretends to grant what the declaration lacks.
- **The sweep needs no label.** The run id is the name's 32 hex digits. A name not `faro-` plus 32 lowercase hex is never touched. Containers carry no label at all.
- **Close inspects nothing.** `rm -f --ignore` by name, then `container exists`: exit 1 is gone; exit 0 or any other answer is an error, so the harvest never starts.
- **A refused line is skipped unless it is a result.** Every line still goes through the one strict decoder. When it refuses a line, the runner reads it once more with `encoding/json` for its `type`. Only `result` forbids success, as before; any other refused line, or another session's non-terminal event, is skipped. The warning goes to `slog` at WARN, message `claude_stream_line_skipped`, with a `reason` attribute. It carries reasons only, never the line's bytes, which may hold anything.
- **Residual X-61**: two Faro data directories on one rootless Podman would sweep each other's containers. The owner runs one daemon.

## Coder brief
Base: branch `simplify-containers` at this change's test commit. Owner decision 2026-12-04, findings 1, 7 and 8. Checkpoint: the combined review after every simplification change merges. Kill metric: the net line count of production code and tests must be negative; the target is at least 500 lines removed.

| AC | Behaviour | Spec scenario |
|---|---|---|
| AC-1 | Agent and check containers: no `--network`, `--http-proxy`, socket mount, `FARO_MODEL_PROXY_SOCKET` or `HTTPS_PROXY`; the isolation flags, tmpfs, `:ro` checkout and placement stay | run-isolation: Default network, Mount allowlist, Unverified isolation |
| AC-2 | `Close` is `rm -f --ignore faro-<hex>`, then `container exists` exit 1; any other answer fails | run-isolation: Close removes by name; The container's end first |
| AC-3 | Startup removes by name each `faro-<32 hex>` whose run is not live, keeps the rest, and fails on a state read error | run-isolation: Stale containers |
| AC-4 | A refused non-result line is skipped with a WARN; a refused or foreign `result` still forbids success | agent-turns: Skipped lines, A strict terminal event |
| AC-5 | `web` declares, loads and pre-approves the web tools; no turn denies a tool; `options.web` follows the declaration | work-types-and-roles: A web stage, Research declaration; agent-turns: Writable turn replay |

Production work:
- **`adapters/podman`**:
  - Delete `proxy.go`, `startProxy`, `stopProxy`, `verifyProxySocket`, `proxyServer`, `sweep.go`'s label logic, `verifiedLabels`, `isUUID` (if unused) and `networkArgs`.
  - Delete the `Settings` fields `InstanceID`, `DeploymentID`, `ProxySocket`, `ProxyDial` and `ProxyAllowed`, leaving `Executable` and `VerifyPlacement`.
  - `createArgs` and `checkCreateArgs` lose `--http-proxy=false`, every `--label`, the socket volume and its env; keep `--read-only-tmpfs=false`.
  - `runTurn` drops `HTTPS_PROXY`.
  - `Close(ctx, job)`: `rm -f --ignore <name>`, then `container exists <name>`: exit 1 is nil, exit 0 is "still present", anything else is the error.
  - `Sweep(ctx, owned)` keeps its signature: `ps --all --format json`, then for each `Names[0]` that is `faro-` plus 32 lowercase hex, the run id with dashes re-inserted, `owned`, then `rm -f --ignore <name>`. `owned`'s error aborts.
- **`adapters/claudecli`**:
  - Delete `deniedTools`. `Turn` builds `--allowedTools` from `writableTools` (an `rw-main` job) plus `WebSearch,WebFetch` when `job.Spec.Agent.Permissions` holds `web`; omit the flag when the list is empty.
  - `Reading.line`: a strict-decode failure, a missing `type` or an over-long line is skipped with `slog.Warn("claude_stream_line_skipped", "reason", …)`. Only when `encoding/json` reads the line's `type` as `result` does it set `malformed`. A foreign-session event that is not a `result` is skipped with a warning and never sets `foreign`.
  - A skipped line moves no clock.
- **`core/graph`**: accept `web` among permissions; drop the network check. **`core/task`**: stop copying `Network`.
- **`engine/intake.go`**: `options.web` true is refused `option_not_allowed` exactly when no agent stage of the declaration declares `web`.
- **`cmd/faro`**:
  - Delete `deploymentFile`, `readOrCreateDeploymentID`, `daemonInstanceEnv`, `deploymentIDEnv`, `modelProxyAllowlist` and the proxy wiring in `container_linux.go`; `uuidv7` and `isUUID` go if nothing else uses them.
  - The payload's runtime is `podman.New(podman.Settings{VerifyPlacement: …})`.
- **`images/agent`**: drop `socat` and `entrypoint.sh`; `ENTRYPOINT ["/usr/bin/tini", "-s", "--", "sleep", "infinity"]`. Ansible rebuilds the image.
- Another branch adds a `local-branch` deliverer (new adapter, its `cmd/faro` registration, the `deliver` stage): stay out of those parts.

Must not:
- Edit `acceptance/`, `tools/`, `testdata/`, `contracts/`, `openspec/` or any `*_test.go`. Report a wrong test with evidence in `questions`.
- Use regex or SQL `LIKE`.
- Run claude, codex, gemini, agy or any agent CLI (openspec is fine).
- Open `.env`, `~/dev/services/_secrets` or `~/.config/faro/*`.
- Cite review, AC or K ids in production comments.
- Archive this change.

Done when plain `make check` is green three runs in a row. Commit in logical pieces and push.

# Node check acceptance

Task 17709, the payload half of remote check placement: a check job placed on a LAN node runs its container there
over ssh and podman. Run `go test -count=1 ./acceptance/nodecheck` on Linux; nothing real is reached.

| Criterion | Tests and expected behavior |
|---|---|
| AC-1 | `TestANodePlacedCheckRunsInTheLocalContainerOnItsNode`: the node is probed (`podman info`), the image loaded and created by its ID, the workspace pushed compressed (`-z`) by `rsync -a --delete` to its own path with no `--link-dest`-like basis (task 124769, AC-2), read-write sources made there; the create is the local check container's (flags, entrypoint, exactly the workspace, scratch and launch mounts and variables) with cgroups on, `--cpu-shares`, `--memory` and `--memory-swap` both the job's `mem_mib`, `--timeout` its `wall_s`; the exec is the local one (`TMPDIR=/scratch`); the host runs no container; nothing is left on the node. |
| AC-1 | `TestAwkwardWordsReachTheNodeIntact`: quotes, `$`, backquotes, a newline, globs and spaces reach the node's podman as the job holds them, and a tmpfs scratch still sets `TMPDIR=/scratch`. |
| AC-1 | `TestTheImageMovesToTheNodeOnceThenIsReused`: two runs, one `podman save` and one `load`; CPU shares in proportion to each run's cpu tokens. |
| AC-1 | `TestANodeChecksExitMapsAsLocallyAndLeavesNothing`: 3 failed, 137 signal `killed`, 125 and 255 `spawn_error`, each leaving nothing. `TestAnUnreachableNodeIsASpawnError`: ssh 255 on every call. |
| AC-1 | `TestAReadOnlySourceMissingOnTheNodeIsAMissingToolchain`: a missing read-only source ends `toolchain_missing` before any create. `TestASIGTERMedNodeCheckLeavesNothingOnTheNode`: SIGTERM mid-check ends the payload interrupted with the node's container, workspace and scratch removed. |
| AC-1 | `TestARunOnANodeSweepsOnlyStaleLeftovers`: a run's start removes a `faro-<32 hex>` container and a workspace-root sibling older than `wall_s` and keeps fresh ones and foreign containers. `TestACheckPlacedOnTheHostStaysOnTheHost` keeps a host placement local. |

## Assumed shape

- The unit environment carries `FARO_NODES`, a JSON object of node id to ssh alias, set by the daemon from
  `[[nodes]]` (`cmd/faro`'s `TestHostPortsCarryTheConfiguredNodesToEveryUnit`); the payload finds `ssh`, `rsync`
  and `podman` on its `PATH`.
- `TestMain` builds the shipped binary once with `-X main.procRoot` at a fixture procfs placing the payload in run
  `01a2724a-b000-…17709`'s lease unit; every fixture's run is that run, a second run under another state dir.

- The payload logs one `node_workspace_pushed` line per push with `stage_run_id`, `node` (the ssh alias) and
  `bytes_sent`, rsync's own total as one plain number.

## Fakes

Each fake is this test binary re-entered by a wrapper (`fakes_test.go`). The node's filesystem is `R/node` over the
fixture root `R`: the fake ssh runs the joined remote command with `/bin/sh -c`, `R` rewritten to `R/node+R` in it
and its stdin (and back in its output), with the node's podman first on `PATH`; it exits 255 for `R/node-down` or a
command ended by a signal, and models a dropped session by leaving the remote command running. The fake rsync
copies by rsync's trailing-slash rule, needs the destination's parent (or `--mkpath`) and honours `--delete`; under `--stats` it prints
rsync's totals with `R/rsync-sent` as the bytes sent, digits grouped by commas unless `--no-human-readable`. The
fake podman models create (a known image, existing bind sources), attached start, inspect, exec (its `check-exit`,
or `check-hang` until removed), rm, ps (name and until filters), save and load.

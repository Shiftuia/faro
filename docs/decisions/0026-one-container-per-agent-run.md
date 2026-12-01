# 0026 Every agent run executes in its own rootless container

## Context
Agent tool permissions do not contain arbitrary subprocesses. Faro needs filesystem, network and lease isolation for every agent stage run on a single-user host.

## Decision
- One execution mode: every agent stage run, any model, runs in a fresh rootless Podman container (crun) that also holds its repair turn; a retry gets a new container. If isolation or placement under the lease cannot be verified, the launch fails.
- Faro holds no Docker authority; rootful Docker is excluded. The Faro supervisor, Git fetch and delivery, broker calls and result validation stay outside the container.
- Container: non-root via `--userns=keep-id`, all capabilities dropped, `no-new-privileges`, read-only digest-pinned image, bounded tmpfs for `/tmp`, `TMPDIR`, `GOTMPDIR`; mounts are only the run's checkout (an independent checkout from the pin, not a linked worktree) and the account state the runner needs. Run files stay on the host, carried over the `podman exec` streams rather than mounted. No host home, live clones, Faro or hostres sockets.
- Network: `--network=none` plus a Unix socket to a trusted allowlisting proxy (model API and OAuth refresh hosts only).
- The CLI's own web tools (`WebSearch`, `WebFetch`) are denied unconditionally on every turn, not gated by job or work type, until research reaches the Internet through a dedicated, controlled faro fetch tool.
- hostres: start the container attached from inside the lease unit with `--cgroups=disabled` so the payload inherits its cgroup. The placement needs no contract change.

## Consequences
Step 10 implements and verifies Linux container execution. Codex, Mac execution, GPU and web fetch follow the first slice.
- Credentials mounted into the container are exposed to the agent; one session per account in the pilot.
- Costs: an image to maintain through Ansible, per-run Go cache at first, tmpfs charged to the lease's memory.
- The host spike passed lease-unit placement and isolation. Memory overflow went to swap because hostres sets no `MemorySwapMax`. Whether to cap swap remains open for hostres.
- PID 1 needs an init (`tini` in the image) or stop waits 90 s. A killed unit leaves a stale Podman record. Faro names containers by run id and runs `podman rm -f` before start and on recovery.

## Status
Active

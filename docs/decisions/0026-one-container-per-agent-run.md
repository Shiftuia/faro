# 0026 Every agent run executes in its own rootless container

## Context
Agent tool permissions do not contain subprocesses; each agent run needs filesystem, network and lease isolation on a single-user host.

## Decision
Every agent stage run and its repair turn run in one fresh rootless Podman container started attached inside the lease unit: non-root, no capabilities, no network, a read-only digest-pinned image. Model traffic goes through a trusted allowlisting proxy socket. Launch fails if isolation or placement cannot be verified. Supervisor, Git, delivery and broker calls stay on the host.

## Why not the alternative
A shared container or rootful Docker exposes more host state and authority, and tool permission lists alone let any subprocess escape them.

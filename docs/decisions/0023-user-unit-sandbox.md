# 0023 Step 10 uses degraded sandbox enforcement on this host

## Context
Step 2 part 2 probed transient user units on systemd 259.9, Linux 7.0.0-44, and cgroup v2 with cpu, memory and pids delegated. The service, its forked child and the child after exec all saw the same enforcement.

## Decision
- Step 10 sets `NoNewPrivileges=yes` and puts the refusing `docker` shim first on `PATH`. The kernel flag survives exec, and the shim exits 126 on PATH lookup.
- Use the stage and role tool allowlist, the shim and the FR-58 post-run checks on this host. Report `sandbox: degraded` through `/health`. Require successful negative and positive probes of the combined filesystem policy before reporting it enforced on another setup.
- Keep IP sockets available for the subscription CLI. `RestrictAddressFamilies=AF_UNIX` works without `PrivateUsers=` and is available for units that require Unix sockets alone.

## Consequences
- `ReadOnlyPaths=`, the paired `ReadWritePaths=` exception, `InaccessiblePaths=`, `PrivateTmp=` and both tested `ProtectHome=` modes left access unchanged. The masked file stayed readable and the test Unix socket accepted connections.
- `TemporaryFileSystem=` and `BindReadOnlyPaths=` exited `226/NAMESPACE` with “Failed to set up mount namespacing: Operation not supported”. `IPAddressDeny=any` allowed the loopback TCP connection.
- `PrivateUsers=yes` changed the UID map and left the mount namespace unchanged. Mount directives triggered a user namespace even with `PrivateUsers=no`. The kernel audit log showed AppArmor denying `CAP_SYS_ADMIN` during mount setup.
- Cause: `kernel.apparmor_restrict_unprivileged_userns = 1`. A host AppArmor profile granting `userns` to the user `systemd` binary may restore the mount directives; rerun the spike script after any host change.
- The host AppArmor profile is backlog (owner, 2026-11-30): every host runs the same degraded mode; revisit when tasks come from external trackers (FR-111) or after an escape.
- The shim governs PATH lookup. FR-58 checks the workspace tree and status plus live checkout HEAD and status, and records changes as `permission_violation`.

## Status
Active

# 0027 D-Bus systemd adapter, and how the daemon hands a unit its isolation settings

## Context
Step 10b wires the production Linux composition. `worker.Systemd` had no real implementation; `FARO_AGENT_IMAGE`, `FARO_MODEL_PROXY_SOCKET` and the instance and deployment IDs a unit's own container isolation needs had no path from the daemon to the payload.

## Decision
- `adapters/systemd` is the production `worker.Systemd`: the user D-Bus session bus (`github.com/godbus/dbus/v5`; vendoring the wire protocol by hand was rejected as needless machinery). It dials lazily, on the first call, never at construction, and redials once the cached connection is found closed, so a replacement user bus after a restart is reached the same way the first one was. `CollectMode` stays `inactive`, never `inactive-or-failed`: a failed unit must still answer `GetUnit` with its own exit evidence. Every call, the initial or a replacement connection setup / handshake included, is bounded by `timeouts.systemd_s` under whatever deadline the caller's own context already carries (K-94); the handshake itself runs outside the adapter mutex, so a stalled one blocks no other call past its own deadline. It dials a private connection it authenticates itself, `dbus.ConnectSessionBus`'s own single blocking call rejected, so closing it once ctx ends can unblock a wedged `Auth` or `Hello`'s own blocked read instead of leaking the dialing goroutine and its socket across retries; the close is disarmed before the connection is cached, so a later call's own deadline never closes a connection still shared. `config` and `hostPorts` refuse a `timeouts.systemd_s` a `time.Duration` cannot hold.
- The daemon passes its own trusted settings to every unit's `Environment=` through an env map on `adapters/systemd`'s own port type, since `worker.UnitSpec` stays free of podman-specific names (architecture: adapters speak their own settings, never the worker's). The unit payload (`faro worker exec`) re-derives its placement from the kernel (`/proc/self/cgroup`) rather than trusting its own environment: its cgroup's last two path components must be exactly the grant's own `lease.json` slice and this run's own unit name, checked before any Podman command.
- `cmd/faro` persists one `deployment-id` file per data directory (a fresh UUIDv7, published by rename from a temporary name so a watcher never observes it being written to) so `podman.Settings.DeploymentID` is stable across daemon generations (K-89); `hostPorts` returns the pre-step-10b `unbuilt` stub whenever `broker = none`, so every daemon test that never touches a unit is unaffected.
- The restricted model proxy's allowlist (`api.anthropic.com`, `platform.claude.com`) is a code constant, not a config field, until a second runner or account needs a different one.

## Consequences
Darwin keeps the `unbuilt` stub (worker's own doc: "a macOS process runtime is not yet proven as an adapter"); selecting `broker = hostres` there degrades to the no-scheduling API composition rather than refusing outright.

## Status
Active

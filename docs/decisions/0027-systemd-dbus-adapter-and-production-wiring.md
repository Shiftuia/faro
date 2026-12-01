# 0027 D-Bus systemd adapter, and how the daemon hands a unit its isolation settings

## Context
Step 10b wires the production Linux composition. `worker.Systemd` had no real implementation; `FARO_AGENT_IMAGE`, `FARO_MODEL_PROXY_SOCKET` and the instance and deployment IDs a unit's own container isolation needs had no path from the daemon to the payload.

## Decision
- `adapters/systemd` is the production `worker.Systemd`: the user D-Bus session bus (`github.com/godbus/dbus/v5`, the only maintained pure-Go D-Bus client; vendoring the wire protocol by hand was rejected as needless machinery). It dials lazily, on the first call, never at construction, so a daemon that schedules nothing never depends on the bus.
- The daemon passes its own trusted settings to every unit's `Environment=` through an env map on `adapters/systemd`'s own port type, since `worker.UnitSpec` stays free of podman-specific names (architecture: adapters speak their own settings, never the worker's). The unit payload (`faro worker exec`) re-derives its placement from the kernel (`/proc/self/cgroup`), trusting the daemon's instance and deployment IDs but never its own cgroup string.
- `cmd/faro` persists one `deployment-id` file per data directory (a fresh UUIDv7 on first start) so `podman.Settings.DeploymentID` is stable across daemon generations (K-89); `hostPorts` returns the pre-step-10b `unbuilt` stub whenever `broker = none`, so every daemon test that never touches a unit is unaffected.
- The restricted model proxy's allowlist (`api.anthropic.com`, `console.anthropic.com`) is a code constant, not a config field, until a second runner or account needs a different one.

## Consequences
Darwin keeps the `unbuilt` stub (worker's own doc: "a macOS process runtime is not yet proven as an adapter"); selecting `broker = hostres` there degrades to the no-scheduling API composition rather than refusing outright. The D-Bus property names (`RuntimeMaxUSec`, `CollectMode`, `Slice`) are exercised only by the `realproc`-tagged H5 gate, not by `make check`.

## Status
Active

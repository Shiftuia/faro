# Step 10b production composition

See [Next in Faro status](../../docs/status.md#next) for AC-1 through AC-5, the implementation constraints and the H5 approval boundary.

| Criterion | Ordinary Linux evidence |
|---|---|
| AC-1 | `TestAgentImageRecipePinsBaseAndCLI` reads images/agent/Containerfile. Each external `FROM` has a literal SHA-256 digest. Install `@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}` using an exact numeric `CLAUDE_CODE_VERSION` default. Use a JSON entrypoint whose first program is the image's absolute `tini` path, supervising an idle command; the recipe installs no `socat`: the CLI reaches the model API over the default network. |
| AC-2 | `TestContainerTurnEnvironmentIsExplicit` poisons the host environment, then checks explicit account and bounded temp settings on the fake exec, and that no proxy variable is set. `TestContainerRefusedInvocationStartsNothing` requires a typed refusal before create, start or exec. |
| AC-3 | `TestPayloadAgentIsolationSettings` builds the shipped command, runs it with only fake Podman on PATH and checks named refusals for a bad or missing image and a placement refusal with a valid image. Derive the unit path from trusted lease handoff and kernel facts. `TestProductionLeasePlacementVerifier` calls the production Linux seam `podman.LeasePlacementVerifier(proc fs.FS, unitCgroup string) func(context.Context, int) error` through `TestLeasePlacementCases` with fake procfs. Accept the granted unit itself or a descendant on a path-component boundary. Refuse missing, malformed, ambiguous and misplaced evidence. The live payload binds the same verifier with the host's procfs. |
| AC-3 | `TestContainerTranscriptAtCollection` compares the assigned session's byte range, full-file digest after a late append and symlink refusal at collection. |
| AC-4 | `TestServeHostresOverUnix` starts the shipped daemon with an empty store, mock Podman inventory and no user bus. It observes versioned health and a persisted session from a fake hostres server on a real Unix socket. Open the user bus when the systemd port first needs it. The existing Step 1 pin tests compare the release, checksum and local checkout. |
| AC-5 | `TestContainerInterruptedTurnStopsInside` models the exec client and its in-container process independently. Cancellation or stall, wall or exit-grace watchdog must end the in-container process before returning. Close the container and suppress repair after a watchdog. `TestContainerExitGraceDoesNotResume` covers a rejected terminal result followed by exit grace. |

Run the ordinary suites with `go test -count=1 ./acceptance/step10 ./acceptance/step10b ./acceptance/daemon`.
The historical Step 9 payload process cases use their host-runner fixture. The placement cases use the `step10b_placement` tag in a child test so the ordinary suite builds before the production verifier exists.

The [Step 10 live gate](../step10/README.md#live-linux-gate) uses the shipped binary, the real granted service cgroup and the synthetic probe image. The unit payload verifies placement. The fixture independently checks host PIDs against the cgroup and keeps the original AC-8 through AC-10. Host provisioning is a separately approved Ansible change.

## ADDED Requirements

### Requirement: One container per check run
A check run SHALL use one fresh rootless container under the agent run's naming, labels, placement check and sweep, its stage's network, its toolchain image never pulled and Faro's own init as entrypoint, with no model socket, proxy or secret, its fresh checkout writable whole, `/tmp` and `/scratch` tmpfs, and run `argv` there by one `podman exec` given only `TMPDIR` and the contract's `env`, each literally.

#### Scenario: Nothing to reach the model (step10: TestCheckContainerHoldsNoModelSocketOrSecret)
- **WHEN** a check runs for a contract with an env list, its payload's own environment holding the model token and Faro's variables
- **THEN** its container mounts no socket and no CLI directory, sets no proxy or Faro variable and mounts the checkout writable with no read-only path; the exec passes every variable as `NAME=value`, only `TMPDIR` and the contract's, and ends with the argv

### Requirement: Check output and time
A check's stdout and stderr SHALL go as one stream to `<run dir>/check.log` (`0600`) up to `output_bytes`, read and counted past it so the command never blocks, and `timeout_s` SHALL bound the command, after which Faro ends it and removes its container. The result's `log_tail` SHALL be the output's last bytes, sanitised so every invalid UTF-8 sequence and every control but tab and newline is U+FFFD, at most 16384 bytes from a character boundary.

#### Scenario: Cap and tail (step10: TestCheckOutputIsCappedAndItsTailSanitised)
- **WHEN** the command writes a line to stderr, then far more than `output_bytes` to stdout, ending in escape sequences, a carriage return, invalid UTF-8, a NUL, a C1 control, a tab and a multibyte last line
- **THEN** `check.log` holds exactly the first `output_bytes` bytes, the stderr line among them; the result counts every byte and is `truncated`; the tail is valid UTF-8 of at most 16384 bytes ending with the last line, each refused byte or control a U+FFFD and the tab kept

## MODIFIED Requirements

### Requirement: One rootless container per agent run
Every agent run and its repair SHALL use one fresh rootless Podman container inside the lease unit: non-root, no capabilities, a read-only image the job names (its stage's `[images.<key>]` row, pinned by digest) and never pulled (`--pull=never`), bounded tmpfs, the run's own model proxy (allowlist `api.anthropic.com`, `platform.claude.com`) and, on an `open` stage only, Podman's ordinary rootless network, web tools denied; launch SHALL fail if isolation or placement is unverified.

#### Scenario: Mount allowlist (step10: TestContainerLaunchAndRepair)
- **WHEN** a run's container starts
- **THEN** it mounts only the checkout (per stage permission, an `rw` run's protected paths read-only beneath it), `<run dir>/cli` read-write with `skills` read-only, and `<run dir>/model.sock`; `job.json`, `result.json`, `exit.json` and `exec.json` go only over `podman exec`

#### Scenario: Isolation (step10: TestContainerRefusesUnverifiedIsolation, TestModelProxyAllowlist)
- **WHEN** isolation cannot be verified; a turn reaches another host; Faro restarts with leftover containers
- **THEN** launch fails; refused; only this deployment's quiet runs' containers go

#### Scenario: The job's image (step10: TestContainerLaunchesTheJobsImage)
- **WHEN** two jobs name different digest-pinned images; a job's image is not pinned by digest
- **THEN** each container launches its own job's image; launch fails before any container command

#### Scenario: Never pulled (step10: TestContainerNeverPulls)
- **WHEN** a run's container is created
- **THEN** its `create` or `run` passes `--pull=never`

#### Scenario: The declared network (step10: TestContainerNetworkFollowsTheDeclaredStage)
- **WHEN** `implement` and `check` both declare `open`; both omit `network`
- **THEN** neither container is created with `--network none`, and the agent's keeps its model socket; both are

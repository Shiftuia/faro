## ADDED Requirements

### Requirement: One container per check run
A check run SHALL use one fresh rootless container under the agent run's naming and placement check, removed by name, best effort, and swept at startup, Podman's default network, its toolchain image never pulled and Faro's own init as entrypoint, with no model socket, proxy or secret, its fresh checkout writable whole, `/tmp` and `/scratch` tmpfs, and run `argv` there by one `podman exec` given only `TMPDIR` and the contract's `env`, each literally.

#### Scenario: Nothing to reach the model (step10: TestCheckContainerHoldsNoModelSocketOrSecret)
- **WHEN** a check runs for a contract with an env list, its payload's own environment holding the model token and Faro's variables
- **THEN** its container mounts no socket and no CLI directory, sets no proxy or Faro variable and mounts the checkout writable with no read-only path; the exec passes every variable as `NAME=value`, only `TMPDIR` and the contract's, and ends with the argv

### Requirement: Check output and time
A check's stdout and stderr SHALL go as one stream to `<run dir>/check.log` (`0600`) up to `output_bytes`, read and counted past it so the command never blocks, and `timeout_s` SHALL bound the command, after which Faro ends it and removes its container. The result's `log_tail` SHALL be the output's last bytes, sanitised so every invalid UTF-8 sequence and every control but tab and newline is U+FFFD, at most 16384 bytes from a character boundary.

#### Scenario: Cap and tail (step10: TestCheckOutputIsCappedAndItsTailSanitised)
- **WHEN** the command writes a line to stderr, then far more than `output_bytes` to stdout, ending in escape sequences, a carriage return, invalid UTF-8, a NUL, a C1 control, a tab and a multibyte last line
- **THEN** `check.log` holds exactly the first `output_bytes` bytes, the stderr line among them; the result counts every byte and is `truncated`; the tail is valid UTF-8 of at most 16384 bytes ending with the last line, each refused byte or control a U+FFFD and the tab kept

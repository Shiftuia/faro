## MODIFIED Requirements

### Requirement: Official CLIs on subscription credentials (FR-28)
Agents SHALL run only through official CLIs on subscription credentials from the runner's owner-only `token_file`, validated when `faro serve` starts and before each turn, its value reaching only that turn's `podman exec` environment; Faro SHALL never pin or install CLI versions.

#### Scenario: Token file (step10b: TestRunnerOwnsTokenFileValidation, TestRuntimeTokenAndPerRunCLIDir)
- **WHEN** the token file is missing, group-readable or replaced between turns; a turn launches
- **THEN** startup or that turn fails first; the token is on `podman exec`'s environment only, never in `podman create`, argv or a file
- **AND** from the host environment the CLI child gets only `RuntimeEnv` names (the container adds `PWD`, `CLAUDE_CONFIG_DIR` and `TMPDIR`); `RuntimeEnv` admits no name that can carry a credential

### Requirement: Writable turns
A turn of an `rw` run SHALL run the CLI non-interactively with `Bash`, `Edit` and `Write` pre-approved and no MCP server it was not given, never bypassing permissions: the container is the boundary (ADR 0026). An `ro` turn SHALL keep its arguments.

#### Scenario: Writable turn replay (step9: TestClaudeRunnerReplaysAWritableTurn)
- **WHEN** the Claude runner plans an `rw` turn over a recorded tool-use capture, then an `ro` turn of the same job
- **THEN** the `rw` command has `--allowedTools` with `Bash`, `Edit` and `Write`, `--strict-mcp-config`, no denied tool and no permission bypass, and classifies as success with its candidate; the `ro` command has neither flag
- **AND** X-59 residual: the replayed capture is `tool-use-ok` (`--allowedTools Read`); the `rw` flags meet the installed CLI first in the first real run, recorded in `docs/status.md`

## REMOVED Requirements

### Requirement: Strict stream lines
**Reason**: re-added as Only the terminal event is strict: a line no decoder reads, or another session's non-terminal event, is logged and skipped instead of forbidding success, and OpenSpec cannot rename a scenario in place.
**Migration**: none.

## ADDED Requirements

### Requirement: Only the terminal event is strict
Every stream line SHALL be checked before dispatch (valid UTF-8, one object with a `type`, no duplicate member, this session's `session_id`, at most 1 MiB). A refused line SHALL add no result, usage, confirmation or progress and SHALL be logged as a warning and skipped, but a refused line that still reads as a `result`, or a `result` of another session, SHALL forbid success.

#### Scenario: Skipped lines (step9: TestClaudeSkipsAnUnreadableStreamLineWithAWarning; step10: TestClaudeStreamParity)
- **WHEN** a line of plain text, one the strict decoder refuses, one with no `type` or another session's event precedes a valid result, on the host and in a container; such a line is the whole stream
- **THEN** the turn succeeds with the result's candidate, session and usage, and one warning names each skipped line's reason; `protocol_error` with no session, as for any stream without its terminal event

#### Scenario: A strict terminal event (step9: TestClaudeStreamTerminalEventIsStrict)
- **WHEN** a `result` holding a lone surrogate, or another session's `result`, precedes a valid result; such a `result` is the whole stream; refused heartbeats repeat
- **THEN** `protocol_error` with no candidate; no terminal event, session, tokens or cost; `stalled` with no session, model or usage
- **AND** X-46: an endless writer is bounded only by the wall budget, a full disk ending the run `lost`; a line over 1 MiB is skipped

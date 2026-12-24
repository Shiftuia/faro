# MCP registry acceptance

Every MCP server a task can get is a named entry of one registry file; a task gets only the entries it names. Run
`go test -short ./acceptance/mcp`. `acceptance/internal/mcptest` builds the registries every suite uses.

## Assumed API

- Contracts as committed: `mcp-registry.v1`; `task-spec.v1` `mcp`; `job.v1` `mcp_home` and the servers' optional
  `token_file` and `account_login`; `config.v1` `mcp_registry_file` and an account's `mcp_home`; `work-type.v2`
  `intake.mcp`; `api-read.v1` `mcp_list`; error code `unknown_mcp_server`; failure class `mcp_signed_out`.
- Package mcp under core: `New(contract.McpRegistry, map[contract.McpSourceKind]Source) (Registry, error)`, `Registry.Entries`,
  `Registry.Lookup`, `MayRequest(entry, workType, role)`; the zero `Registry` is empty. The port `Source`:
  `Check(entry) error`, `Admit(contract.TaskSpecMcpElem) []Misfit` (`Member`, `Message`),
  `Access(entry, Session) contract.AgentSpecMcpServersElem` (`Session`: `Given`, `TokenFile`) and
  `SignIn(entry, contract.Account) *contract.McpSignIn`, nil where the kind has none.
- Package mcpsource under adapters: `All(Logins)` is one source per kind; `Logins` has
  `MCPSignIn(contract.Account, contract.McpServerName, contract.McpServerURL) contract.McpSignIn`.
- `config.LoadMCPRegistry(path, sources) (mcp.Registry, error)`.
- `engine.Engine`: `SetMCPRegistry(mcp.Registry)`, `SetMCPCLIs(map[contract.CLI][]contract.McpSourceKind)`, and
  `Reload(ctx, cfg, models, registry, revision, types)`; `api.ReadDeps.MCP func() mcp.Registry`.
- `worker.MCPRunner` has `MCPSignIn(home, server, url) contract.McpSignIn` beside the kinds it gives; `worker.MCPCLIs`
  answers those kinds per CLI.

## Acceptance

| Criterion | Tests |
|---|---|
| AC-1 | this suite's registry, source and loader tests; daemon: `TestServeRefusesABadMCPRowOrHomeNamingIt`, `TestServeShowsSignInsAndFollowsRegistryReloads`; step12: `TestTheMCPReadListsTheRegistry`, `TestCLIMCPListPrintsTheRegistry`, `TestUIMCPShowsTheRegistryReadOnly` |
| AC-2 | agentrun's MCP tests; step9: `TestATurnWithAnAccountLoginRunsInTheAccountsMCPHome`, `TestASignedOutMCPServerFailsTheRunByName`; step10: `TestAgentRunTurnGetsTheTasksMCPServersAndNoOther`, `TestAnAccountLoginTurnMountsTheAccountsMCPHome`; daemon: `TestARegistryKeepsTheEntriesOfOpenTasks`; `TestTheUpgradeRenamesStoredMCPServers` |
| AC-3 | `TestTheShippedRegistryHoldsElevenLabsAndStudioMedia` |

Open until the first host run: the layout of the CLI's sign-in file (`mcptest.SignIn`), that a server named by
`--mcp-config` uses the sign-in stored for its name and url, and what the stream says of a sign-in that has expired.

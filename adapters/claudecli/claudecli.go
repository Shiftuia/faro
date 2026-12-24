// Package claudecli is the Runner adapter of the Claude CLI (ADR 0030): it
// validates its account's token file, plans each turn's command line and
// environment from an invocation, and reads its stream-json protocol into a
// typed worker.InvocationResult, on the host or inside a container alike,
// since the host or container that carries a turn frames only what Turn
// itself names. It holds a result against nothing but the CLI's own
// protocol; the worker holds it against the stage's contract.
package claudecli

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const (
	// name is the runner identity this adapter signs its failures under.
	name = "claude"
	// binary is looked up on the PATH of wherever the turn runs: the host, or
	// inside a container.
	binary = "claude"
	// homeEnv names the variable that points the CLI at its per-run config
	// directory, `<run dir>/cli` (ADR 0029).
	homeEnv        = "CLAUDE_CONFIG_DIR"
	maxHandleBytes = 128
)

// writableTools are pre-approved on an rw-main turn alone: Bash, Edit and Write, the edits the
// container's isolation bounds rather than an interactive permission prompt (ADR 0026).
const writableTools = "Bash,Edit,Write"

// webTools are pre-approved on a turn whose stage declares permission web alone: the CLI's own
// web tools, since the container reaches the Internet over its default network like any other
// agent on the host (ADR 0026).
const webTools = "WebSearch,WebFetch"

// Runner is the worker.Runner of the Claude CLI.
type Runner struct{}

var _ worker.Runner = (*Runner)(nil)

// NamesOwnSessions is false: the CLI runs the session id its caller assigns.
func (*Runner) NamesOwnSessions() bool { return false }

// ReportsUsage is true: its stream names the account's usage windows on every run.
func (*Runner) ReportsUsage() bool { return true }

// GivesMCP is every kind: --mcp-config names a server with a bearer header or without one, and the CLI then adds
// the sign-in its config directory holds.
func (*Runner) GivesMCP() []contract.McpSourceKind {
	return []contract.McpSourceKind{
		contract.McpSourceKindNone, contract.McpSourceKindSecretFile,
		contract.McpSourceKindAccountLogin, contract.McpSourceKindClient,
	}
}

// New returns the runner.
func New() *Runner { return &Runner{} }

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

// deniedTools are the CLI's own web tools, denied on every turn until
// research reaches the Internet through a dedicated, controlled faro fetch
// tool instead (ADR 0026): no work type offers them today, and
// nothing a job states can turn them back on.
const deniedTools = "WebSearch,WebFetch"

// writableTools are pre-approved on an rw-main turn alone: Bash, Edit and Write, the edits the
// container's isolation bounds rather than an interactive permission prompt (ADR 0026).
const writableTools = "Bash,Edit,Write"

// runtimeEnv names all a subscription child takes from the host: what a
// program needs to run, and nothing that can carry a credential or choose a
// provider. It is every turn's Inherit.
var runtimeEnv = []string{
	"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "SHELL", "TERM", "TMPDIR", "TZ", "USER",
}

// Runner is the worker.Runner of the Claude CLI.
type Runner struct{}

var _ worker.Runner = (*Runner)(nil)

// New returns the runner.
func New() *Runner { return &Runner{} }

// ProtectedPaths is the CLI's own per-repo settings a writable checkout protects, added to
// Faro's floor before the repo contract's own.
func (r *Runner) ProtectedPaths() []contract.RelPath {
	return []contract.RelPath{".claude/", ".mcp.json"}
}

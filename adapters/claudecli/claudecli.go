// Package claudecli is the Runner adapter of the Claude CLI (ADR 0030): it
// validates its account's token file, plans each turn's command line and
// environment from an invocation, and reads its stream-json protocol into a
// typed worker.InvocationResult, on the host or inside a container alike,
// since the host or container that carries a turn frames only what Turn
// itself names. It holds a result against nothing but the CLI's own
// protocol; the worker holds it against the stage's contract.
package claudecli

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contracts"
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

// WireSchema is the agent-facing copy of an output contract's schema, on one
// line.
func WireSchema(output contract.OutputContract) (string, error) {
	var file string
	switch output {
	case contract.OutputContractFaroResultResearchV1:
		file = "wire/result.research.v1.json"
	case contract.OutputContractFaroDeliveryV1:
		return "", fmt.Errorf("faro produces %s itself: no agent answers with it", output)
	default:
		return "", fmt.Errorf("unknown output contract %q", output)
	}
	raw, err := contracts.Wire.ReadFile(file)
	if err != nil {
		return "", err
	}
	return compact(raw)
}

func compact(raw []byte) (string, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "", err
	}
	return out.String(), nil
}

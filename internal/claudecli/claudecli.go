// Package claudecli is the Claude CLI's wire protocol shared by every runner
// that carries its turns, on the host or inside a container, held once so the
// two runners cannot disagree on one stream: the
// command line and environment of one process, the typed stream-json events
// it emits, the watchdogs over it, and the cumulative-cost accounting its
// terminal event feeds. It holds a result against nothing but the CLI's own
// protocol; a runner's worker.Process or worker.AgentRuntime holds it against
// the stage's contract, and alone starts and frames the process itself:
// directly on the host, or through a container's exec.
package claudecli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contracts"
	"github.com/Shiftuia/faro/worker"
)

const (
	// Name is the runner identity every adapter of this CLI reports and signs
	// its failures under, whatever starts the process.
	Name = "claude"
	// Subscription is the one credential mode this protocol serves: the
	// account named by the run's token file (ADR 0029).
	Subscription = "subscription"
	// HomeEnv names the variable that points the CLI at its per-run config
	// directory, `<run dir>/cli` (ADR 0029).
	HomeEnv = "CLAUDE_CONFIG_DIR"
	maxHandleBytes = 128
)

// deniedTools are the CLI's own web tools, denied on every turn until
// research reaches the Internet through a dedicated, controlled faro fetch
// tool instead (ADR 0026): no work type offers them today, and
// nothing a job states can turn them back on.
const deniedTools = "WebSearch,WebFetch"

// RuntimeEnv names all a subscription child takes from the payload's
// environment and the invocation's: what a program needs to run, and nothing
// that can carry a credential or choose a provider.
var RuntimeEnv = []string{
	"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "SHELL", "TERM", "TMPDIR", "TZ", "USER",
}

// Launch is one CLI process as a runner will start it from its argv onward.
// The binary name and how the process itself is framed, directly or through
// a container's exec, stay the runner's own.
type Launch struct {
	Args []string
	Env  []string
	// Home is `<run dir>/cli`, the run's own per-run CLI config directory
	// (ADR 0029).
	Home      string
	Workspace string
	// Session is the handle the process is started with; Fresh marks one that
	// starts the session.
	Session string
	Fresh   bool
	// SessionFallback marks a resume whose session left no transcript in this
	// run's CLI directory: Session instead names the fresh one Fresh starts
	// (X-43).
	SessionFallback bool
	Output          contract.OutputContract
	Limits  Limits
	// CostBefore is what the session had cost already, nil when that is
	// unknown.
	CostBefore *big.Rat
}

// Plan turns an invocation into the CLI process to start, or says why no
// runner of this protocol will start one. Refused before any process starts.
func Plan(in worker.Invocation) (Launch, error) {
	var out Launch
	// Identity and credential mode are two questions: neither answers the other.
	if in.RunnerID != Name {
		return out, fmt.Errorf("unknown runner %q", in.RunnerID)
	}
	if in.CredentialMode != Subscription {
		return out, fmt.Errorf("unsupported credential mode %q", in.CredentialMode)
	}
	agent := in.Job.Spec.Agent
	if agent == nil {
		return out, fmt.Errorf("a %s job has no agent", in.Job.Kind)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return out, fmt.Errorf("unsupported output mode %q", agent.OutputMode)
	}
	schema, err := WireSchema(agent.OutputContract)
	if err != nil {
		return out, err
	}
	out.Output = agent.OutputContract
	out.Home = filepath.Join(string(in.Job.Paths.RunDir), "cli")
	out.Workspace = filepath.Clean(string(in.Job.Paths.Workspace))
	if !filepath.IsAbs(out.Home) || !filepath.IsAbs(out.Workspace) {
		return out, fmt.Errorf("CLI home %q and workspace %q must be absolute", out.Home, out.Workspace)
	}
	out.Session = agent.Session.SessionID
	var selector string
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
		selector, out.Fresh = "--session-id", true
		if out.Session == "" {
			if out.Session, err = NewHandle(); err != nil {
				return out, err
			}
		}
	case contract.AgentSpecSessionModeResume:
		selector = "--resume"
		// X-43: a retry's run directory is its own, never one an earlier
		// attempt kept (each attempt has its own), so every invocation of an
		// attempt beyond the first checks for the transcript the CLI's own
		// --resume lookup needs, repairs included: a repair resumes the
		// session the run's own turns so far actually used, fresh-started or
		// not, which this check is what confirms.
		if in.Job.Attempt > 1 && !hasTranscript(out.Home, out.Workspace, out.Session) {
			if out.Session, err = NewHandle(); err != nil {
				return out, err
			}
			selector, out.Fresh, out.SessionFallback = "--session-id", true, true
		}
	default:
		return out, fmt.Errorf("unknown session mode %q", agent.Session.Mode)
	}
	if !SafeHandle(out.Session) {
		return out, fmt.Errorf("unusable session handle %q", out.Session)
	}
	if agent.Route.Model == "" || agent.Route.Effort == "" {
		return out, fmt.Errorf("the route names no model or effort")
	}
	out.CostBefore = StartingCost(agent.Session, out.Fresh)
	out.Args = []string{
		"-p", "--output-format", "stream-json", "--verbose", "--json-schema", schema,
		"--model", string(agent.Route.Model), "--effort", string(agent.Route.Effort),
		"--disallowedTools", deniedTools,
		selector, out.Session,
	}
	out.Env = Environment(in.Env, out.Home, out.Workspace)
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	timeouts := in.Job.Timeouts
	out.Limits = Limits{
		Wall:      in.Wall,
		Stall:     seconds(timeouts.StallS),
		ExitGrace: seconds(timeouts.ExitGraceS),
		StopGrace: seconds(timeouts.StopGraceS),
	}
	if out.Limits.Wall <= 0 {
		out.Limits.Wall = seconds(timeouts.WallS)
	}
	return out, nil
}

// WireSchema is the agent-facing copy of an output contract's schema, on one
// line.
func WireSchema(output contract.OutputContract) (string, error) {
	var name string
	switch output {
	case contract.OutputContractFaroResultResearchV1:
		name = "wire/result.research.v1.json"
	case contract.OutputContractFaroDeliveryV1:
		return "", fmt.Errorf("faro produces %s itself: no agent answers with it", output)
	default:
		return "", fmt.Errorf("unknown output contract %q", output)
	}
	raw, err := contracts.Wire.ReadFile(name)
	if err != nil {
		return "", err
	}
	return compact(raw)
}

// Environment is the child's whole environment: the runtime variables the
// payload has, replaced by those the invocation adds, and the per-run CLI
// config directory, which alone says where the CLI keeps its state. One list
// filters both sources.
func Environment(added map[string]string, home, workspace string) []string {
	out := []string{HomeEnv + "=" + home, "PWD=" + workspace}
	for _, name := range RuntimeEnv {
		value, ok := added[name]
		if !ok {
			value, ok = os.LookupEnv(name)
		}
		if ok {
			out = append(out, name+"="+value)
		}
	}
	return out
}

// SafeHandle reports a session handle that can be an argument and a file
// name as it is. Beyond that it is the CLI's business.
func SafeHandle(handle string) bool {
	if handle == "" || len(handle) > maxHandleBytes || !utf8.ValidString(handle) ||
		strings.HasPrefix(handle, "-") || handle == "." || handle == ".." {
		return false
	}
	return !strings.ContainsFunc(handle, func(r rune) bool {
		return r <= ' ' || r == 0x7f || r == '/' || r == '\\'
	})
}

// NewHandle issues a session handle in the form the CLI accepts, a random
// UUID that identifies nothing of faro's.
func NewHandle() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("session handle: %w", err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func compact(raw []byte) (string, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "", err
	}
	return out.String(), nil
}

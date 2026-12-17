// Package opencodecli is the Runner adapter of the OpenCode CLI (ADR 0036): it checks its account's home
// directory, plans each turn's command line and environment from an invocation, and reads the
// `opencode run --format json` event stream into a typed worker.InvocationResult, on the host or inside a
// container alike. The account is a HOME directory the CLI keeps its sign-in and sessions in, as agy's is
// (ADR 0034), so the turn names it and a container mounts it; nothing of it is ever copied or handed over.
// OpenCode publishes no quota and has no usage command: a limit is read from the answer the CLI gives, and
// its reset window, when the answer states none, is the account's own config (task.LimitResetsAt). The
// worker holds a result against the stage's contract.
package opencodecli

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const (
	// name is the runner identity this adapter signs its failures under.
	name = "opencode"
	// binary is looked up on the PATH of wherever the turn runs: the host, or inside a container.
	binary = "opencode"
	// homeEnv points the CLI at its account's home, which holds its sign-in and sessions.
	homeEnv = "HOME"
	// maxSessionBytes bounds a session id the CLI names.
	maxSessionBytes = 128
)

// Runner is the worker.Runner of the OpenCode CLI.
type Runner struct{}

var _ worker.Runner = (*Runner)(nil)

// New returns the runner.
func New() *Runner { return &Runner{} }

// NamesOwnSessions reports that the CLI names each session itself: a fresh turn takes no session id from
// its caller.
func (*Runner) NamesOwnSessions() bool { return true }

// Transcript is nil: the CLI keeps its sessions in a store no runner can point at, so no record is ever
// trusted; the run's stdout capture is kept regardless (ADR 0035).
func (*Runner) Transcript(contract.Job, contract.TranscriptRef, string) *contract.TranscriptRef {
	return nil
}

// Secrets validates one account (ADR 0036): token_file is the account's HOME, checked by
// worker.CheckHomeAccount. No secret is handed over: the account is its home.
func (*Runner) Secrets(path string) ([]worker.Secret, error) {
	return nil, worker.CheckHomeAccount(path)
}

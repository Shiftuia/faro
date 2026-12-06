// Package codexcli is the Runner adapter of the Codex CLI (ADR 0030): it validates its account's
// login file, plans each turn's command line and environment from an invocation, and reads the
// `codex exec --json` event stream into a typed worker.InvocationResult, on the host or inside a
// container alike. The account is a CODEX_HOME directory the CLI reads and refreshes in place
// (ADR 0029, amended), so the turn names it and a container mounts it; no login value is ever
// copied or handed over. The worker holds a result against the stage's contract.
package codexcli

import (
	"github.com/Shiftuia/faro/worker"
)

const (
	// name is the runner identity this adapter signs its failures under.
	name = "codex"
	// binary is looked up on the PATH of wherever the turn runs: the host, or inside a container.
	binary = "codex"
	// homeEnv points the CLI at its account's home, which holds auth.json and the sessions.
	homeEnv = "CODEX_HOME"
	// loginFile is the one file of an account's home faro names: the account's token_file.
	loginFile = "auth.json"
	// sessionsDir holds the CLI's rollout files, one per thread, under year/month/day directories.
	sessionsDir = "sessions"
	// maxThreadBytes bounds a thread id the CLI names.
	maxThreadBytes = 128
)

// runtimeEnv names all a child takes from the host: what a program needs to run, and nothing that
// can carry a credential, choose an account or choose a provider (CODEX_HOME, OPENAI_API_KEY and
// OPENAI_BASE_URL among them). It is every turn's Inherit.
var runtimeEnv = []string{
	"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "SHELL", "TERM", "TMPDIR", "TZ", "USER",
}

// Runner is the worker.Runner of the Codex CLI.
type Runner struct{}

var (
	_ worker.Runner       = (*Runner)(nil)
	_ worker.SessionOwner = (*Runner)(nil)
)

// New returns the runner.
func New() *Runner { return &Runner{} }

// NamesOwnSessions reports that the CLI names each thread itself: a fresh turn takes no session id
// from its caller.
func (*Runner) NamesOwnSessions() bool { return true }

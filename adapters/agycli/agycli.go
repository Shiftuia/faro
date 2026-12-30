// Package agycli is the Runner adapter of the Antigravity CLI (ADR 0034): it checks its account's
// home directory, plans each turn's command line and environment from an invocation, and reads
// the `agy --print= --input-format stream-json --output-format stream-json` event stream into a typed worker.InvocationResult, on
// the host or inside a container alike. The account is a HOME directory the CLI signs in and
// refreshes in place, as the other home-account runner's account is (ADR 0033), so the turn names it and a
// container mounts it; no sign-in value is ever copied or handed over. The worker holds a result
// against the stage's contract.
package agycli

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/worker"
)

const (
	// name is the runner identity this adapter signs its failures under.
	name = "agy"
	// binary is looked up on the PATH of wherever the turn runs: the host, or inside a container.
	binary = "agy"
	// homeEnv points the CLI at its account's home, which holds its sign-in and conversations.
	homeEnv = "HOME"
	// maxConversationBytes bounds a conversation id the CLI names.
	maxConversationBytes = 128
	// familyGemini is the model catalog's family of the models the CLI serves.
	familyGemini contract.Key = "gemini"
)

// Runner is the worker.Runner of the Antigravity CLI.
type Runner struct {
	// usage tells what a failed turn's own words do not, nil for no lookup.
	usage quota.Prober
}

var _ worker.Runner = (*Runner)(nil)

// New returns the runner with no usage lookup.
func New() *Runner { return &Runner{} }

// NewWithUsage returns the runner that asks usage about a failure its turn left unexplained or
// undated.
func NewWithUsage(usage quota.Prober) *Runner { return &Runner{usage: usage} }

// NamesOwnSessions reports that the CLI names each conversation itself: a fresh turn takes no
// session id from its caller.
func (*Runner) NamesOwnSessions() bool { return true }

// ServesFamilies names the one model family the CLI serves.
func (*Runner) ServesFamilies() []contract.Key { return []contract.Key{familyGemini} }

// Transcript is nil: the CLI keeps its conversations in a store no runner can point at, so no
// record is ever trusted.
func (*Runner) Transcript(contract.Job, contract.TranscriptRef, string) *contract.TranscriptRef {
	return nil
}

// Package sshcmd builds the ssh client calls Faro makes to a node: the one owner of ssh's options, of the
// quoting a remote command needs and of the status ssh itself fails with. It runs nothing, and names no
// command a node runs: the adapters that reach a node build on it.
package sshcmd

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// options are every call's: never a prompt, and a node that does not answer in 10 seconds is unreachable.
var options = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}

// FailureExit is the status ssh itself ends with when it cannot reach or keep the node. The command it ran
// can end with it too, an accepted residual that is retried as any spawn failure.
const FailureExit = 255

// pipeGrace bounds how long a killed ssh may keep its output pipes: whatever still holds them past it is cut,
// so an ended session never blocks its caller.
const pipeGrace = 5 * time.Second

// Options are ssh's options before the destination, for a caller that builds the whole call itself.
func Options() []string { return slices.Clone(options) }

// Remote is one node, reached by the ssh alias its config row names.
type Remote struct{ alias string }

// New is the node behind alias.
func New(alias string) Remote { return Remote{alias: alias} }

// Alias is the ssh alias of the node, as a rsync destination also names it.
func (r Remote) Alias() string { return r.alias }

// Command is the ssh call that runs argv on the node, not yet started. ssh joins its words with spaces into
// one string the node's shell parses again, so every word is quoted to reach the command as it is. "--" ends
// the options, so no alias can pose as one.
func (r Remote) Command(ctx context.Context, argv ...string) *exec.Cmd {
	args := append(Options(), "--", r.alias)
	for _, word := range argv {
		args = append(args, Quote(word))
	}
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.WaitDelay = pipeGrace
	return cmd
}

// Quote is word as one POSIX shell word, whatever it holds: single quotes keep everything literal, and a
// single quote in it ends the quoting, is escaped, and starts it again.
func Quote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

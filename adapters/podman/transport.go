package podman

import (
	"context"
	"os/exec"

	"github.com/Shiftuia/faro/internal/sshcmd"
)

// Transport is how a Runtime reaches a podman: the local binary, or one on another machine. It is the one
// seam between the container lifecycle, which is the same everywhere, and where its commands run.
type Transport interface {
	// Podman is the command that runs podman with args, not yet started.
	Podman(ctx context.Context, args ...string) *exec.Cmd
	// FailureExit is the exit status the transport itself ends with when it cannot reach podman, which no
	// podman command can tell from its own; 0 when the transport has none.
	FailureExit() int
}

type local struct{ executable string }

// Local is the transport of the podman binary on this machine; an empty executable means "podman" resolved
// on PATH.
func Local(executable string) Transport { return local{executable: executable} }

func (l local) Podman(ctx context.Context, args ...string) *exec.Cmd {
	executable := l.executable
	if executable == "" {
		executable = "podman"
	}
	return exec.CommandContext(ctx, executable, args...)
}

func (local) FailureExit() int { return 0 }

// nodeTransport is the podman of a node, reached over ssh.
type nodeTransport struct{ remote sshcmd.Remote }

func (n nodeTransport) Podman(ctx context.Context, args ...string) *exec.Cmd {
	return n.remote.Command(ctx, append([]string{"podman"}, args...)...)
}

func (nodeTransport) FailureExit() int { return sshcmd.FailureExit }

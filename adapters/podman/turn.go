package podman

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// loopbackProxy is the HTTPS_PROXY every container turn is given explicitly:
// the image's own bridge from this loopback address to the trusted model
// proxy's mounted Unix socket.
const loopbackProxy = "http://127.0.0.1:8080"

// runTurn runs one CLI turn of run inside name, through podman exec, framing
// whatever command and environment turn plans: the container runtime names
// no CLI of its own. A refusal precedes every container side effect (INV-3);
// the caller verifies this before the container is ever touched.
func (r *Runtime) runTurn(
	ctx context.Context, name string, run contract.UUID, turn worker.Turn, secrets []worker.Secret,
) (worker.InvocationResult, error) {
	args := []string{"exec", "--interactive", "--workdir", turn.Workspace()}
	for _, kv := range turn.Env() {
		args = append(args, "--env", kv)
	}
	args = append(args, "--env", "TMPDIR=/tmp", "--env", "HTTPS_PROXY="+loopbackProxy)
	for _, s := range secrets {
		// Bare, never "=<value>": podman reads the name from its own process
		// environment (cmd.Env below) and passes it through, so no secret
		// value ever appears in this argv (ADR 0029).
		args = append(args, "--env", s.Name)
	}
	args = append(args, name)
	args = append(args, turn.Command()...)
	cmd := exec.Command(r.settings.executable(), args...)
	cmd.Env = execEnv(secrets)
	got, err := turn.Run(ctx, cmd)
	if got.Watchdog != "" || ctx.Err() != nil {
		// The local exec client is reaped either way; what it started inside the
		// container is not. Nothing may reuse or recreate this run's container
		// once an interruption could not confirm that work had stopped.
		// A removal failure here means that confirmation never came, and must
		// surface rather than be swallowed: it is the one evidence that the
		// in-container process might still be running.
		if teardownErr := r.endContainer(name, run); teardownErr != nil {
			if ctx.Err() != nil {
				// Returned on its own: joining it onto err, which can be
				// nothing more than ctx's own error, would let worker.turns
				// mistake an unconfirmed teardown for a clean cancellation.
				return worker.InvocationResult{}, fmt.Errorf("adapters/podman: remove container after interruption: %w", teardownErr)
			}
			err = errors.Join(err, fmt.Errorf("remove container after interruption: %w", teardownErr))
		}
	}
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/podman: %w", err)
	}
	return got, nil
}

// execEnv is the podman exec subprocess's own environment: the caller's,
// with any ambient value of a secret's name replaced by the value this turn
// validated from the account's token file, so podman's bare --env
// passthrough forwards the right value into the container regardless of
// what a poisoned host variable carried (ADR 0029).
func execEnv(secrets []worker.Secret) []string {
	named := make(map[string]bool, len(secrets))
	for _, s := range secrets {
		named[s.Name] = true
	}
	ambient := os.Environ()
	out := make([]string, 0, len(ambient)+len(secrets))
	for _, kv := range ambient {
		if name, _, ok := strings.Cut(kv, "="); ok && named[name] {
			continue
		}
		out = append(out, kv)
	}
	for _, s := range secrets {
		out = append(out, s.Name+"="+s.Value)
	}
	return out
}

// endContainer force-removes name and marks run's container unusable for any
// further turn: an interruption that could not confirm the in-container
// process had stopped must not let a repair, or any later call, reuse or
// recreate it beside it. Its removal failure is returned rather than
// swallowed: a caller that cannot confirm the container is gone must not
// treat the interruption as cleanly closed.
func (r *Runtime) endContainer(name string, run contract.UUID) error {
	r.mu.Lock()
	delete(r.containers, run)
	r.ended[run] = true
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := r.podman(ctx, "rm", "-f", "--ignore", name)
	return err
}

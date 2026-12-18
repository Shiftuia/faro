package podman

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// runTurn runs one CLI turn of job inside name, through podman exec, framing
// whatever command and environment turn plans: the container runtime names
// no CLI of its own. A refusal precedes every container side effect (INV-3);
// the caller verifies this before the container is ever touched.
func (r *Runtime) runTurn(
	ctx context.Context, name string, job contract.Job, turn worker.Turn, secrets []worker.Secret,
) (worker.InvocationResult, error) {
	cmd := exec.Command(r.settings.executable(), turnExecArgs(name, job, turn, secrets)...)
	cmd.Env = execEnv(r.settings.environ(), secrets)
	got, err := turn.Run(ctx, cmd)
	if got.Watchdog != "" || ctx.Err() != nil {
		// The local exec client is reaped either way; what it started inside the
		// container is not. Nothing may reuse or recreate this run's container
		// once an interruption could not confirm that work had stopped.
		// A removal failure here means that confirmation never came, and must
		// surface rather than be swallowed: it is the one evidence that the
		// in-container process might still be running.
		if teardownErr := r.endContainer(name, job.StageRunID); teardownErr != nil {
			if err == nil && ctx.Err() == nil && got.TerminalEvent && got.Result != nil {
				// A terminal result is the turn's outcome and the removal only the
				// adapter's housekeeping: dropping the result would class a finished
				// turn spawn_error. The container is already marked ended, so no
				// later turn reuses it; the GC sweep removes it.
				slog.Warn("podman_remove_after_terminal_result", "container", name, "stage_run", job.StageRunID, "error", teardownErr)
			} else if ctx.Err() != nil {
				// Returned on its own: joining it onto err, which can be
				// nothing more than ctx's own error, would let worker.turns
				// mistake an unconfirmed teardown for a clean cancellation.
				return worker.InvocationResult{}, fmt.Errorf("adapters/podman: remove container after interruption: %w", teardownErr)
			} else {
				err = errors.Join(err, fmt.Errorf("remove container after interruption: %w", teardownErr))
			}
		}
	}
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/podman: %w", err)
	}
	return got, nil
}

// turnExecArgs is the podman exec command of one CLI turn of job in name: the turn's own workdir
// and env, then TMPDIR by containerTMPDIR (the same rule createArgs used for the container's own
// create), each secret's bare name, the container's name and the turn's command.
func turnExecArgs(name string, job contract.Job, turn worker.Turn, secrets []worker.Secret) []string {
	args := []string{"exec", "--interactive", "--workdir", turn.Workspace()}
	for _, kv := range turn.Env() {
		args = append(args, "--env", kv)
	}
	args = append(args, "--env", "TMPDIR="+containerTMPDIR(job))
	for _, s := range secrets {
		// Bare, never "=<value>": podman reads the name from its own process
		// environment (cmd.Env below) and passes it through, so no secret
		// value ever appears in this argv (ADR 0029).
		args = append(args, "--env", s.Name)
	}
	args = append(args, name)
	return append(args, turn.Command()...)
}

// execEnv is the podman exec subprocess's own environment: ambient, the
// settings' environment, with any ambient value of a secret's name replaced by the value this turn
// validated from the account's token file, so podman's bare --env
// passthrough forwards the right value into the container regardless of
// what a poisoned host variable carried (ADR 0029).
func execEnv(ambient []string, secrets []worker.Secret) []string {
	named := make(map[string]bool, len(secrets))
	for _, s := range secrets {
		named[s.Name] = true
	}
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

// accountHomes are the account homes turn asks to have mounted, each an absolute, clean path
// that a volume spec can carry as it is: a refusal precedes every container side effect (INV-3).
func accountHomes(turn worker.Turn) ([]string, error) {
	homes := turn.Mounts()
	for _, home := range homes {
		if !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" || strings.ContainsAny(home, ":,\x00") {
			return nil, fmt.Errorf("adapters/podman: %w: unusable account home %q", worker.ErrRefused, home)
		}
	}
	return homes, nil
}

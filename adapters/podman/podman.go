// Package podman isolates every agent stage run inside its own fresh
// rootless Podman container (ADR 0026): verified placement under the broker's
// lease, a read-only digest-pinned image, no capabilities, Podman's own
// default rootless network, and bounded tmpfs for /tmp. It sits behind the
// worker's AgentRuntime port and runs its invocation's own Runner through
// podman exec, framing whatever command, environment and secret that Runner
// plans: it names no CLI of its own. A check placed on a LAN node runs the same container there, the
// Runtime's podman reached over ssh (NodeSandbox).
package podman

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Settings configures the runtime. VerifyPlacement is required for a run's
// own container: a launch with no verifier configured is refused before any
// agent command can reach the container.
type Settings struct {
	// Executable is the local podman binary; empty means "podman" resolved on PATH.
	Executable string
	// Transport reaches the podman the runtime drives; nil is the local one, by Executable.
	Transport Transport
	// VerifyPlacement checks that the container's host PID sits under the run's
	// granted lease. A nil VerifyPlacement refuses the launch.
	VerifyPlacement func(ctx context.Context, pid int) error
	// Environ is the environment of every podman process, as NAME=value
	// entries; nil means the daemon's own. It is how a caller, a parallel
	// test above all, hands podman its variables without the process-wide
	// environment.
	Environ []string
}

func (s Settings) environ() []string {
	if s.Environ != nil {
		return s.Environ
	}
	return os.Environ()
}

func (s Settings) executable() string {
	if s.Executable != "" {
		return s.Executable
	}
	return "podman"
}

func (s Settings) transport() Transport {
	if s.Transport != nil {
		return s.Transport
	}
	return Local(s.Executable)
}

// Runtime is the worker's AgentRuntime, one per daemon.
type Runtime struct {
	settings Settings

	mu         sync.Mutex
	containers map[contract.UUID]*container
	// ended marks a run whose container was force-removed after an
	// interruption that could not confirm the in-container process had
	// stopped: no later call may reuse or recreate a container for it.
	ended map[contract.UUID]bool
}

// container is one run's live container.
type container struct {
	name string
}

var _ worker.AgentRuntime = (*Runtime)(nil)

// New returns the runtime over settings.
func New(settings Settings) *Runtime {
	return &Runtime{settings: settings, containers: map[contract.UUID]*container{}, ended: map[contract.UUID]bool{}}
}

// Run runs one CLI turn of job inside its run's container, creating and
// verifying it on the run's first turn and reusing it for a repair. A nil
// runner, a Turn refusal and a Secrets error are all checked before the
// container is ever touched (INV-3). The account's token file is
// re-validated and read before every turn, this one included, never only
// once at startup (ADR 0029): a bad token file refuses the turn before
// podman create or exec ever runs.
func (r *Runtime) Run(ctx context.Context, invocation worker.Invocation) (worker.InvocationResult, error) {
	if invocation.Runner == nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/podman: %w: no runner", worker.ErrRefused)
	}
	turn, err := invocation.Runner.Turn(invocation)
	if err != nil {
		return worker.InvocationResult{}, err
	}
	secrets, err := invocation.Runner.Secrets(string(invocation.Job.Spec.Agent.TokenFile))
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/podman: %w: %w", worker.ErrRefused, err)
	}
	homes, err := accountHomes(turn)
	if err != nil {
		return worker.InvocationResult{}, err
	}
	c, err := r.ensure(ctx, invocation.Job, homes)
	if err != nil {
		return worker.InvocationResult{}, err
	}
	return r.runTurn(ctx, c.name, invocation.Job, turn, secrets)
}

// Close ends and removes job's run's container by its deterministic name,
// whether or not this process's Run ever created it: a run a dead daemon
// generation left behind is closed exactly the same way a restart's drain
// does (ADR 0026). It inspects nothing: a forced, absence-tolerant removal by
// name, then Podman's own "container exists" must answer absent (exit 1).
// Any other answer, which confirms nothing, is an error (run-isolation: "The
// container's end is confirmed, never assumed"), so the harvest a failure
// here would gate never starts.
func (r *Runtime) Close(ctx context.Context, job contract.Job) error {
	r.mu.Lock()
	delete(r.containers, job.StageRunID)
	r.mu.Unlock()
	name := runName(job.StageRunID)
	if _, err := r.podman(ctx, "rm", "-f", "--ignore", name); err != nil {
		return fmt.Errorf("adapters/podman: close: %w", err)
	}
	exists, err := r.containerExists(ctx, name)
	if err != nil {
		return fmt.Errorf("adapters/podman: close: %w", err)
	}
	if exists {
		return fmt.Errorf("adapters/podman: close: %s is still present after its removal", name)
	}
	return nil
}

// containerExists reports whether Podman's own "container exists" answers present for name:
// exit 0 is present, exit 1 is absent (podman's own documented contract), and any other exit or
// process failure confirms nothing.
func (r *Runtime) containerExists(ctx context.Context, name string) (bool, error) {
	_, err := r.podman(ctx, "container", "exists", name)
	switch {
	case err == nil:
		return true, nil
	case podmanAbsent(err):
		return false, nil
	default:
		return false, err
	}
}

// podmanAbsent reports whether err is podman's own exit code 1, the status both "container
// exists" and inspect use for a container that is not there; any other exit, or a process
// failure that never reached podman's own exit status, is not.
func podmanAbsent(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 1
}

func (r *Runtime) ensure(ctx context.Context, job contract.Job, homes []string) (*container, error) {
	r.mu.Lock()
	ended := r.ended[job.StageRunID]
	c, ok := r.containers[job.StageRunID]
	r.mu.Unlock()
	if ended {
		return nil, fmt.Errorf("adapters/podman: %w: the run's container ended after an interruption", worker.ErrRefused)
	}
	if ok {
		return c, nil
	}
	c, err := r.launch(ctx, job, homes)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.containers[job.StageRunID] = c
	r.mu.Unlock()
	return c, nil
}

// launch runs launchSteps and settles its failure's teardown in one place. A
// launch that fails after its own context ended is a clean cancellation when
// the container's removal is confirmed: it returns ctx's error, the one signal
// worker.turns reads as an interruption (a killed podman command alone would
// read as a spawn failure). An unconfirmed removal is returned on its own, so
// a cancellation never stands in for a container that might still be there. A
// launch that fails by itself keeps its own error first and joins the removal
// failure after it.
func (r *Runtime) launch(ctx context.Context, job contract.Job, homes []string) (*container, error) {
	c, created, err := r.launchSteps(ctx, job, homes)
	if err == nil {
		return c, nil
	}
	cancelled := ctx.Err() != nil
	if !created && !cancelled {
		return nil, err
	}
	teardownErr := r.teardown(runName(job.StageRunID))
	switch {
	case cancelled && teardownErr != nil:
		return nil, fmt.Errorf("adapters/podman: remove container after cancelled launch: %w", teardownErr)
	case cancelled:
		return nil, fmt.Errorf("adapters/podman: launch: %w", ctx.Err())
	}
	return nil, errors.Join(err, teardownErr)
}

// launchSteps verifies every launch prerequisite, force-removes a stale
// container of the run's name, creates and starts the fresh one attached, and
// verifies its placement before any agent command may reach it. created
// reports that podman create was attempted, so launch knows a container may
// need removing.
func (r *Runtime) launchSteps(ctx context.Context, job contract.Job, homes []string) (c *container, created bool, err error) {
	if err := r.Verify(ctx); err != nil {
		return nil, false, err
	}
	if job.Spec.Agent == nil {
		return nil, false, errors.New("adapters/podman: an isolated run needs an agent spec")
	}
	if err := VerifyImagePin(job.Spec.Agent.Image); err != nil {
		return nil, false, err
	}
	name := runName(job.StageRunID)
	if _, err := r.podman(ctx, "rm", "-f", "--ignore", name); err != nil {
		return nil, false, fmt.Errorf("adapters/podman: remove stale container: %w", err)
	}
	if _, err := r.podman(ctx, createArgs(name, job, homes...)...); err != nil {
		return nil, true, fmt.Errorf("adapters/podman: create container: %w", err)
	}
	pid, err := r.startAttached(ctx, name)
	if err != nil {
		return nil, true, err
	}
	// Placement is a prerequisite of every launch: without a verifier, or
	// without a positive host PID to give it, the launch is refused before any
	// agent command can reach the container (INV-3).
	if r.settings.VerifyPlacement == nil {
		return nil, true, errors.New("adapters/podman: no placement verifier configured")
	}
	if err := r.settings.VerifyPlacement(ctx, pid); err != nil {
		return nil, true, fmt.Errorf("adapters/podman: verify placement: %w", err)
	}
	return &container{name: name}, true, nil
}

// teardown force-removes name with a context of its own: a failed launch's
// context may already be done. Its own removal failure is returned rather
// than swallowed, so a caller can tell a confirmed teardown from one it
// could not confirm.
func (r *Runtime) teardown(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := r.podman(ctx, "rm", "-f", "--ignore", name)
	return err
}

// startAttached starts name attached in the background and polls its
// inspection until it reports running with a positive host PID, returning
// that PID. An attached start that fails or ends before the container is ever
// observed running surfaces its own error instead of a bare timeout, and a
// running container with no usable PID is refused at once rather than
// retried, since the fact would not change.
func (r *Runtime) startAttached(ctx context.Context, name string) (int, error) {
	started := make(chan error, 1)
	go func() {
		_, err := r.podman(context.Background(), "start", "--attach", name)
		started <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		pid, running, err := r.inspect(ctx, name)
		switch {
		case err == nil && running && pid > 0:
			return pid, nil
		case err == nil && running:
			return 0, fmt.Errorf("adapters/podman: %s: reported a nonpositive container PID", name)
		}
		select {
		case startErr := <-started:
			if startErr != nil {
				return 0, fmt.Errorf("adapters/podman: start: %w", startErr)
			}
			return 0, fmt.Errorf("adapters/podman: %s: container ended before it was observed running", name)
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(20 * time.Millisecond):
			if time.Now().After(deadline) {
				if err == nil {
					err = errors.New("container did not report running")
				}
				return 0, fmt.Errorf("adapters/podman: %s: %w", name, err)
			}
		}
	}
}

func (r *Runtime) inspect(ctx context.Context, name string) (pid int, running bool, err error) {
	out, err := r.podman(ctx, "inspect", "--format", "json", name)
	if err != nil {
		return 0, false, err
	}
	var inspected []struct {
		State struct {
			Pid     int
			Running bool
		}
	}
	if err := json.Unmarshal(out, &inspected); err != nil {
		return 0, false, fmt.Errorf("adapters/podman: inspect: %w", err)
	}
	if len(inspected) != 1 {
		return 0, false, errors.New("adapters/podman: inspect: expected one container")
	}
	return inspected[0].State.Pid, inspected[0].State.Running, nil
}

// Verify reads podman's own facts and refuses an unverifiable or
// disallowed runtime before any container is touched.
func (r *Runtime) Verify(ctx context.Context) error {
	out, err := r.podman(ctx, "info", "--format", "json")
	if err != nil {
		return fmt.Errorf("adapters/podman: info: %w", err)
	}
	var info struct {
		Host struct {
			Security struct {
				Rootless bool `json:"rootless"`
			} `json:"security"`
			OCIRuntime struct {
				Name string `json:"name"`
			} `json:"ociRuntime"`
			CgroupVersion string `json:"cgroupVersion"`
		} `json:"host"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return fmt.Errorf("adapters/podman: info: %w", err)
	}
	if !info.Host.Security.Rootless {
		return errors.New("adapters/podman: podman is not rootless")
	}
	if info.Host.OCIRuntime.Name != "crun" {
		return errors.New("adapters/podman: OCI runtime is not crun: " + info.Host.OCIRuntime.Name)
	}
	if info.Host.CgroupVersion != "v2" {
		return errors.New("adapters/podman: cgroup version is not v2: " + info.Host.CgroupVersion)
	}
	return nil
}

// VerifyImagePin refuses an image that is not pinned by digest.
func VerifyImagePin(image string) error {
	_, digest, ok := strings.Cut(image, "@sha256:")
	if !ok || len(digest) != 64 || !isHex(digest) {
		return errors.New("adapters/podman: image is not pinned by digest: " + image)
	}
	return nil
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return len(s) > 0
}

// runName is the container name of a run: faro-<32 hex>.
func runName(run contract.UUID) string {
	return "faro-" + strings.ReplaceAll(string(run), "-", "")
}

// command is podman with args over the runtime's transport, in the runtime's environment.
func (r *Runtime) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := r.settings.transport().Podman(ctx, args...)
	cmd.Env = r.settings.environ()
	return cmd
}

// podman runs one podman command and returns its stdout.
func (r *Runtime) podman(ctx context.Context, args ...string) ([]byte, error) {
	return output(r.command(ctx, args...))
}

// output runs cmd and returns its stdout; a failure names the command and carries its stderr.
func output(cmd *exec.Cmd) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

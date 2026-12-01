// Package podman isolates every agent stage run inside its own fresh
// rootless Podman container (ADR 0026): verified placement under the broker's
// lease, a read-only digest-pinned image, no capabilities, no network but a
// Unix socket to the trusted model proxy, and bounded tmpfs for /tmp. It sits
// behind the worker's AgentRuntime port and runs the Claude CLI through
// podman exec instead of directly on the host, sharing internal/claudecli's
// command line and stream-json protocol with the host runner (ADR 0025).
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
	"github.com/Shiftuia/faro/internal/claudecli"
	"github.com/Shiftuia/faro/worker"
)

// Settings configures the runtime. Every field is required, VerifyPlacement
// included: a launch with no verifier configured is refused before any
// agent command can reach the container.
type Settings struct {
	// Executable is the podman binary; empty means "podman" resolved on PATH.
	Executable string
	// Image is the agent runner image, refused unless pinned by digest.
	Image string
	// InstanceID is this daemon's instance, recorded as the faro.instance label
	// of every container it starts.
	InstanceID contract.UUID
	// DeploymentID is stable across daemon generations of one data directory,
	// recorded as the faro.deployment label of every container this runtime
	// starts. Sweep touches only a container whose freshly inspected label
	// matches it, so a second Faro data directory on the same rootless Podman
	// never removes the other's live containers (K-89).
	DeploymentID contract.UUID
	// ProxySocket is the trusted model proxy's Unix socket, mounted into the
	// container; refused if it cannot be found.
	ProxySocket string
	// VerifyPlacement checks that the container's host PID sits under the run's
	// granted lease. A nil VerifyPlacement refuses the launch.
	VerifyPlacement func(ctx context.Context, pid int) error
}

func (s Settings) executable() string {
	if s.Executable != "" {
		return s.Executable
	}
	return "podman"
}

// Runtime is the worker's AgentRuntime, one per daemon.
type Runtime struct {
	settings Settings

	mu         sync.Mutex
	containers map[contract.UUID]*container
	// ended marks a run whose container was force-removed after an
	// interruption that could not confirm the in-container process had
	// stopped: no later call may reuse or recreate a container for it (K-87).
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
// verifying it on the run's first turn and reusing it for a repair. A plan
// refusal is checked before the container is ever touched (K-90, INV-3).
// The account's token file is re-validated and read before every turn, this
// one included, never only once at config load (ADR 0029): a bad token file
// refuses the turn before podman create or exec ever runs.
func (r *Runtime) Run(ctx context.Context, invocation worker.Invocation) (worker.InvocationResult, error) {
	if _, err := claudecli.Plan(invocation); err != nil {
		return worker.InvocationResult{}, fmt.Errorf("%w: %w", worker.ErrRefused, err)
	}
	token, err := claudecli.Token(string(invocation.Job.Spec.Agent.TokenFile))
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/podman: %w: %w", worker.ErrRefused, err)
	}
	c, err := r.ensure(ctx, invocation.Job)
	if err != nil {
		return worker.InvocationResult{}, err
	}
	return r.runTurn(ctx, c.name, invocation, token)
}

// Close ends and removes job's run's container by its deterministic name,
// whether or not this process's Run ever created it: a run a dead daemon
// generation left behind is closed exactly the same way a restart's drain
// does (ADR 0026). It inspects the name first and removes only the
// verified immutable ID of a container whose freshly inspected faro.run label
// is this run's own; one already gone, or one whose labels no longer verify,
// leaves nothing more to do.
func (r *Runtime) Close(ctx context.Context, job contract.Job) error {
	r.mu.Lock()
	delete(r.containers, job.StageRunID)
	r.mu.Unlock()
	id, run, _, valid, err := r.verifiedLabels(ctx, runName(job.StageRunID))
	if err != nil || !valid || run != string(job.StageRunID) {
		return nil
	}
	if _, err := r.podman(ctx, "rm", "-f", "--ignore", id); err != nil {
		return fmt.Errorf("adapters/podman: close: %w", err)
	}
	return nil
}

func (r *Runtime) ensure(ctx context.Context, job contract.Job) (*container, error) {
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
	c, err := r.launch(ctx, job)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.containers[job.StageRunID] = c
	r.mu.Unlock()
	return c, nil
}

// launch verifies every launch prerequisite, force-removes a stale container
// of the run's name, creates and starts the fresh one attached, and verifies
// its placement before any agent command may reach it.
func (r *Runtime) launch(ctx context.Context, job contract.Job) (*container, error) {
	if err := r.verifyHost(ctx); err != nil {
		return nil, err
	}
	if err := verifyImagePin(r.settings.Image); err != nil {
		return nil, err
	}
	if err := verifyProxySocket(r.settings.ProxySocket); err != nil {
		return nil, err
	}
	if !isUUID(string(r.settings.DeploymentID)) {
		return nil, errors.New("adapters/podman: no deployment id configured")
	}
	name := runName(job.StageRunID)
	if _, err := r.podman(ctx, "rm", "-f", "--ignore", name); err != nil {
		return nil, fmt.Errorf("adapters/podman: remove stale container: %w", err)
	}
	if _, err := r.podman(ctx, createArgs(name, r.settings, job)...); err != nil {
		return nil, fmt.Errorf("adapters/podman: create container: %w", err)
	}
	pid, err := r.startAttached(ctx, name)
	if err != nil {
		if teardownErr := r.teardown(name); teardownErr != nil {
			// A launch that ended with its own context must still surface
			// a teardown it could not confirm on its own: joining it onto
			// err, which can be nothing more than ctx's own error, would
			// let a confirmed cancellation stand in for a container that
			// might still be running (K-87, kfix7 round 2).
			return nil, fmt.Errorf("adapters/podman: remove container after cancelled launch: %w", teardownErr)
		}
		return nil, err
	}
	// Placement is a prerequisite of every launch: without a verifier, or
	// without a positive host PID to give it, the launch is refused before any
	// agent command can reach the container (INV-3).
	if r.settings.VerifyPlacement == nil {
		return nil, errors.Join(errors.New("adapters/podman: no placement verifier configured"), r.teardown(name))
	}
	if err := r.settings.VerifyPlacement(ctx, pid); err != nil {
		return nil, errors.Join(fmt.Errorf("adapters/podman: verify placement: %w", err), r.teardown(name))
	}
	return &container{name: name}, nil
}

// teardown force-removes name with a context of its own: a failed launch's
// context may already be done. Its own removal failure is returned rather
// than swallowed, so a caller can tell a confirmed teardown from one it
// could not confirm (K-87).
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

// verifyHost reads podman's own facts and refuses an unverifiable or
// disallowed runtime before any container is touched.
func (r *Runtime) verifyHost(ctx context.Context) error {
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

// verifyImagePin refuses an image that is not pinned by digest.
func verifyImagePin(image string) error {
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

// verifyProxySocket refuses a socket that cannot be found.
func verifyProxySocket(path string) error {
	if path == "" {
		return errors.New("adapters/podman: no model proxy socket configured")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("adapters/podman: proxy socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("adapters/podman: proxy socket is not a socket: " + path)
	}
	return nil
}

// runName is the container name of a run: faro-<32 hex>.
func runName(run contract.UUID) string {
	return "faro-" + strings.ReplaceAll(string(run), "-", "")
}

// podman runs one podman command and returns its stdout.
func (r *Runtime) podman(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, r.settings.executable(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", r.settings.executable(), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

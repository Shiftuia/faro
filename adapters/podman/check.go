package podman

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// checkEntrypoint overrides the toolchain image's own, untrusted entrypoint with tini supervising
// an idle command as PID 1: the check's argv reaches the container only through podman exec, and
// the image's own ENTRYPOINT/CMD, arbitrary and never the agent's, would otherwise decide whether
// the container even starts (run-isolation: "Faro's own init as entrypoint"). Without tini as PID
// 1, a check that starts background helpers leaves orphaned children unreaped.
const checkEntrypoint = "/usr/bin/tini"

// checkEntrypointArgs follow checkEntrypoint as the container's CMD: tini's "--" separator, then
// the idle command it supervises.
var checkEntrypointArgs = []string{"--", "sleep", "infinity"}

var _ worker.Sandbox = (*Runtime)(nil)

// RunCommand runs one check command inside its own fresh container (run-isolation: "One container
// per check run"): create, start it attached, verify its placement, run the argv once through
// podman exec with spec.Output as its combined stdout and stderr, then always remove the
// container, whatever became of the command.
func (r *Runtime) RunCommand(ctx context.Context, spec worker.CommandSpec) (worker.CommandResult, error) {
	if spec.Job.Spec.Check == nil {
		return worker.CommandResult{}, errors.New("adapters/podman: a check run needs a check spec")
	}
	if err := r.Verify(ctx); err != nil {
		return worker.CommandResult{}, err
	}
	if err := VerifyImagePin(spec.Job.Spec.Check.Image); err != nil {
		return worker.CommandResult{}, err
	}
	return r.runCheck(ctx, spec, localPlan(spec.Job))
}

// localPlan is the plan of a check under this host's lease: no cgroup of its own, the container inherits the
// lease unit's, whose placement is verified.
func localPlan(job contract.Job) checkPlan {
	return checkPlan{image: job.Spec.Check.Image, confine: []string{"--cgroups", "disabled"}, placed: true}
}

// RunRemoteCheck is RunCommand for a runtime whose transport reaches a podman outside this host's lease
// (run-isolation: "A check on a node"): the container is created by image, the identity the machine holds
// the job's toolchain image under, and keeps its own cgroup with CPU by weight and memory capped, since
// no lease unit holds it. Its caller has verified the podman (Verify) and the job's image pin, and has the
// image and the job's workspace and sources on that machine.
func (r *Runtime) RunRemoteCheck(ctx context.Context, spec worker.CommandSpec, image string) (worker.CommandResult, error) {
	if spec.Job.Spec.Check == nil {
		return worker.CommandResult{}, errors.New("adapters/podman: a check run needs a check spec")
	}
	return r.runCheck(ctx, spec, checkPlan{image: image, confine: remoteLimits(spec.Job)})
}

// checkPlan is what differs between a check container under the lease's cgroup and one elsewhere.
type checkPlan struct {
	// image is what podman create names.
	image string
	// confine is the create flags that place the container's cgroup and bound its resources.
	confine []string
	// placed makes the run verify the container's host PID under the lease before any command reaches it.
	placed bool
}

// cpuSharesPerToken is podman's own default CPU weight (1024) for each CPU token of the job: a lone check
// uses every idle thread of its machine and two share it in proportion to their tokens, as the broker weighs
// a lease; never a quota. 256 tokens, the most a lease holds, reach podman's own maximum.
const cpuSharesPerToken = 1024

// remoteLimits are the create flags of a container that holds its own cgroup: CPU by weight, memory a hard
// ceiling with no swap (swap equal to memory), and the job's wall budget as the container's own timeout, the
// backstop for one nothing removes.
func remoteLimits(job contract.Job) []string {
	memory := strconv.Itoa(job.Capacity.MemMiB) + "m"
	return []string{
		"--cpu-shares", strconv.Itoa(max(job.Capacity.CPUTokens, 1) * cpuSharesPerToken),
		"--memory", memory, "--memory-swap", memory,
		"--timeout", strconv.Itoa(job.Timeouts.WallS),
	}
}

// runCheck is the lifecycle of one check container, the same wherever it runs.
func (r *Runtime) runCheck(ctx context.Context, spec worker.CommandSpec, plan checkPlan) (worker.CommandResult, error) {
	job := spec.Job
	name := runName(job.StageRunID)
	if _, err := r.podman(ctx, "rm", "-f", "--ignore", name); err != nil {
		return worker.CommandResult{}, fmt.Errorf("adapters/podman: remove stale container: %w", err)
	}
	if _, err := r.podman(ctx, checkCreateArgs(name, job, plan)...); err != nil {
		return worker.CommandResult{}, fmt.Errorf("adapters/podman: create check container: %w", err)
	}
	// The container's end is confirmed, never assumed (run-isolation): every exit of this
	// function, whatever the command left, tears it down.
	defer func() { _ = r.teardown(name) }()
	pid, err := r.startAttached(ctx, name)
	if err != nil {
		return worker.CommandResult{}, err
	}
	if plan.placed {
		if r.settings.VerifyPlacement == nil {
			return worker.CommandResult{}, errors.New("adapters/podman: no placement verifier configured")
		}
		if err := r.settings.VerifyPlacement(ctx, pid); err != nil {
			return worker.CommandResult{}, fmt.Errorf("adapters/podman: verify placement: %w", err)
		}
	}
	return r.execCheckCommand(ctx, name, job, spec.Output)
}

// checkCreateArgs is the podman create command of a fresh, confined check container
// (run-isolation: "One container per check run"): crun, the plan's cgroup and resources, no capability, no
// new privilege, Podman's own default rootless network, a read-only pinned toolchain image with
// bounded tmpfs for /tmp and /scratch, the checkout mounted writable whole, its job's dev.launch
// mounts and variables (a configured git read credential's file mounted read-only, and a declared
// toolchain cache, among them) just before the image, and Faro's own idle entrypoint. No CLI
// directory and no Faro variable ever reaches it.
func checkCreateArgs(name string, job contract.Job, plan checkPlan) []string {
	workspace := string(job.Paths.Workspace)
	args := []string{
		"create", "--name", name, "--pull", "never",
		"--runtime", "crun",
	}
	args = append(args, plan.confine...)
	args = append(args,
		"--userns", "keep-id", "--cap-drop", "all",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--read-only-tmpfs=false",
		"--tmpfs", "/tmp:size=512m,mode=1777",
		"--entrypoint", checkEntrypoint,
		"--volume", workspace+":"+workspace+":rw",
	)
	if checkTMPDIR(job) == "/scratch" {
		args = appendScratch(args, job.Dev)
	}
	args = appendDevLaunch(args, job.Dev)
	return append(append(args, plan.image), checkEntrypointArgs...)
}

// checkTMPDIR is /scratch when job declares a `[dev] scratch_mib`, the same condition under
// which checkCreateArgs mounts it as a tmpfs of that size; otherwise /tmp, the container's
// bounded default. A declared scratch is the toolchain's own working space (run-isolation: "One
// container per check run"): Go's build and module caches, test temp dirs and any other scratch
// a check's argv needs all belong there instead of the much smaller /tmp.
func checkTMPDIR(job contract.Job) string {
	if job.Dev != nil && job.Dev.ScratchMiB != nil {
		return "/scratch"
	}
	return "/tmp"
}

// execCheckCommand runs job's check argv once by podman exec, bounded by its own timeout_s
// (run-isolation: "Check output and time"): past it this ends the exec client, and the deferred
// teardown in RunCommand removes the container. The exec passes only TMPDIR and the contract's
// own env, each a literal NAME=value, and ends with the argv.
func (r *Runtime) execCheckCommand(ctx context.Context, name string, job contract.Job, output io.Writer) (worker.CommandResult, error) {
	spec := job.Spec.Check
	execCtx, cancel := context.WithTimeout(ctx, time.Duration(*spec.TimeoutS)*time.Second)
	defer cancel()
	cmd := r.command(execCtx, checkExecArgs(name, job)...)
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	if execCtx.Err() != nil && ctx.Err() == nil {
		// The exec client is reaped; the deferred teardown in RunCommand ends the container.
		return worker.CommandResult{TimedOut: true}, nil
	}
	if ctx.Err() != nil {
		return worker.CommandResult{}, ctx.Err()
	}
	if err == nil {
		code := int64(0)
		return worker.CommandResult{ExitCode: &code}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		// podman exec itself, not the contained command, exits 125 (podman's own error),
		// 126 (found but not executable) or 127 (not found), and its transport its own
		// failure status when it never reached podman: that is a launch failure, never a verdict.
		if code := exitErr.ExitCode(); r.launchFailed(code) {
			return worker.CommandResult{}, fmt.Errorf("adapters/podman: check exec: launch failed: exit %d", code)
		}
		exitCode, signal := checkExit(exitErr)
		return worker.CommandResult{ExitCode: exitCode, Signal: signal}, nil
	}
	return worker.CommandResult{}, fmt.Errorf("adapters/podman: check exec: %w", err)
}

// launchFailed reports an exec client's exit status that is no verdict of the command it ran.
func (r *Runtime) launchFailed(code int) bool {
	failure := r.settings.transport().FailureExit()
	return code == 125 || code == 126 || code == 127 || (failure > 0 && code == failure)
}

// checkExecArgs is the podman exec command that runs job's check argv once in name
// (run-isolation: "One container per check run"): TMPDIR by checkTMPDIR, then the contract's own
// env, each a literal NAME=value, and the exec ends with the argv.
func checkExecArgs(name string, job contract.Job) []string {
	spec := job.Spec.Check
	args := []string{"exec", "--workdir", string(job.Paths.Workspace), "--env", "TMPDIR=" + checkTMPDIR(job)}
	for _, e := range spec.Env {
		args = append(args, "--env", e.Name+"="+e.Value)
	}
	args = append(args, name)
	return append(args, job.Dev.CheckArgv...)
}

// checkExit is the exec client's own exit, as faro/result.check.v1 holds it: a signal's name, by
// signal.String(), or else the process's own exit code, never both. An exit of 128+n is the shell
// convention for a command that a signal n killed, so it is reported as that signal too.
func checkExit(exitErr *exec.ExitError) (*int64, *string) {
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		name := status.Signal().String()
		return nil, &name
	}
	code := int64(exitErr.ExitCode())
	if code >= 129 {
		name := syscall.Signal(code - 128).String()
		return nil, &name
	}
	return &code, nil
}

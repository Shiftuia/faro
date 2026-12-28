package podman

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/sshcmd"
	"github.com/Shiftuia/faro/worker"
)

// NodeSandbox is the worker's Sandbox for a check placed on a node (run-isolation: "A check on a node"): the
// same container as the host's, created on the node by the same runtime over ssh, with the image and the
// workspace moved there first and nothing left there after.
type NodeSandbox struct {
	runtime    *Runtime
	images     ImageTransfer
	workspaces WorkspaceTransfer
}

var _ worker.Sandbox = (*NodeSandbox)(nil)

// NewNodeSandbox is the Sandbox of the node behind the ssh alias; the image locks go in the job's temp root,
// the one directory every run of the daemon shares. gitTimeout is how long the git that makes a workspace
// self-contained may make no progress.
func NewNodeSandbox(alias string, gitTimeout time.Duration) *NodeSandbox {
	node := sshcmd.New(alias)
	return &NodeSandbox{
		runtime:    New(Settings{Transport: nodeTransport{remote: node}}),
		images:     ImageTransfer{Host: Local(""), Node: node},
		workspaces: WorkspaceTransfer{Node: node, GitTimeout: gitTimeout},
	}
}

// RunCommand runs spec's check on the node: it probes the node's podman, sweeps what earlier runs left,
// finds the read-only sources, moves the image and the workspace, then runs the container, and removes the
// workspace whatever became of the command (the container removes itself). A node that fails any step is an
// error, never a verdict; a missing read-only source wraps prepare.ErrToolchainMissing.
func (s *NodeSandbox) RunCommand(ctx context.Context, spec worker.CommandSpec) (worker.CommandResult, error) {
	job := spec.Job
	if job.Spec.Check == nil {
		return worker.CommandResult{}, errors.New("adapters/podman: a check run needs a check spec")
	}
	if err := VerifyImagePin(job.Spec.Check.Image); err != nil {
		return worker.CommandResult{}, err
	}
	if err := s.runtime.Verify(ctx); err != nil {
		return worker.CommandResult{}, err
	}
	// Nothing outlives the wall budget: its own timeout ends a container, so what is older is nobody's.
	age := time.Duration(job.Timeouts.WallS) * time.Second
	if err := s.runtime.SweepStale(ctx, age); err != nil {
		return worker.CommandResult{}, err
	}
	if err := s.workspaces.Sweep(ctx, job, age); err != nil {
		return worker.CommandResult{}, err
	}
	defer func() {
		if err := s.workspaces.Remove(job); err != nil {
			slog.Warn("node_workspace_remove_failed", "stage_run_id", string(job.StageRunID), "error", err.Error())
		}
	}()
	if err := s.workspaces.Require(ctx, job); err != nil {
		return worker.CommandResult{}, err
	}
	image, err := s.imagesFor(job).Ensure(ctx, job.Spec.Check.Image)
	if err != nil {
		return worker.CommandResult{}, err
	}
	if err := s.workspaces.Push(ctx, job); err != nil {
		return worker.CommandResult{}, err
	}
	return s.runtime.RunRemoteCheck(ctx, spec, image)
}

// imagesFor is the image transfer with its locks in job's temp root unless one was set: the root is the one
// directory every run shares, where a unit's own TMPDIR is private to it.
func (s *NodeSandbox) imagesFor(job contract.Job) ImageTransfer {
	images := s.images
	if images.LockDir == "" {
		images.LockDir = string(job.Paths.TempRoot)
	}
	return images
}

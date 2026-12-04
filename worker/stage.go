package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// StageAdapter holds what differs between the stage kinds of a job. A new kind
// needs one.
type StageAdapter interface {
	// Prompt assembles what the stage's CLI reads, nil for a stage without one.
	// pins is the job's own Prepare, by repo id: a resumed or retried run gets
	// a new Prepare and new pins.
	Prompt(ctx context.Context, job contract.Job, instructions Instructions, pins prepare.Pins) ([]byte, error)
	// Kind is the kind of the job's first invocation.
	Kind(job contract.Job) (contract.InvocationKind, error)
}

// Instructions resolves the pinned role text of an agent job.
type Instructions func(ctx context.Context, job contract.Job) (role string, err error)

// adapterFor returns the adapter of a job whose spec matches its kind.
func adapterFor(job contract.Job) (StageAdapter, error) {
	switch job.Kind {
	case contract.StageKindExecute:
		if job.Spec.Agent == nil || job.Spec.Deliver != nil {
			return nil, errors.New("worker: an execute job needs an agent spec alone")
		}
		return agentStage{}, nil
	case contract.StageKindDeliver:
		if job.Spec.Deliver == nil || job.Spec.Agent != nil {
			return nil, errors.New("worker: a deliver job needs a deliver spec alone")
		}
		return deliverStage{}, nil
	case contract.StageKindCheck:
		if job.Spec.Check == nil || job.Spec.Agent != nil || job.Spec.Deliver != nil {
			return nil, errors.New("worker: a check job needs a check spec alone")
		}
		return checkStage{}, nil
	default:
		return nil, errors.New("worker: unknown stage kind " + string(job.Kind))
	}
}

// agentStage runs a CLI agent under a role.
type agentStage struct{}

// Prompt keeps one order: the stage preamble, the role's instructions, the
// stage's, the task with its acceptance criteria, the typed stage inputs and,
// for a job with repos, the commit each one is pinned to.
func (agentStage) Prompt(ctx context.Context, job contract.Job, instructions Instructions, pins prepare.Pins) ([]byte, error) {
	agent := job.Spec.Agent
	role, err := instructions(ctx, job)
	if err != nil {
		return nil, fmt.Errorf("worker: instructions of role %s: %w", agent.Role, err)
	}
	inputs, err := encode(agent.Inputs)
	if err != nil {
		return nil, err
	}
	permissions := make([]string, 0, len(agent.Permissions))
	for _, p := range agent.Permissions {
		permissions = append(permissions, string(p))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Stage %s\n\nWork type %s, version %d, attempt %d. Permissions: %s.\n",
		job.Stage, agent.WorkType.Name, agent.WorkType.Version, job.Attempt, strings.Join(permissions, ", "))
	fmt.Fprintf(&b, "Finish with exactly one result that satisfies the output contract %s.\n\n", agent.Result.ID)
	fmt.Fprintf(&b, "%s\n\n%s\n\n", role, agent.Guidance)
	fmt.Fprintf(&b, "# Task %d: %s\n\n%s\n\n## Acceptance criteria\n\n", agent.Task.Seq, agent.Task.Title, agent.Task.BriefMD)
	for _, item := range agent.Task.Acceptance {
		fmt.Fprintf(&b, "AC-%d: %s\n", item.N, item.Text)
	}
	fmt.Fprintf(&b, "\n## Stage inputs\n\n```json\n%s\n```\n", inputs)
	if len(job.Repos) > 0 {
		b.WriteString("\n## Repositories\n\n")
		for _, repo := range job.Repos {
			mount := "`.`"
			if len(job.Repos) > 1 {
				mount = "`" + string(repo.RepoID) + "/`"
			}
			pin := pins[repo.RepoID]
			fmt.Fprintf(&b, "- `%s` at `%s` (branch `%s`), mounted at %s; cite as `%s@%s:<path>:<line>`.\n",
				repo.RepoID, pin, repo.MainBranch, mount, repo.RepoID, pin)
		}
	}
	if job.Dev != nil {
		if err := devPrompt(&b, job, pins); err != nil {
			return nil, err
		}
	}
	return []byte(b.String()), nil
}

// devPrompt renders an rw-main job's checkout, its protected and read-only paths and its check,
// from the published job alone. The checkout's commit and source name the run its output
// continues (checkout.from_run), else the task's base branch, else the main branch; its own .git
// is never listed read-only, since Prepare mounts the whole checkout writable; the check argv is
// one compact JSON array, never joined with spaces.
func devPrompt(b *strings.Builder, job contract.Job, pins prepare.Pins) error {
	repo := job.Repos[0]
	commit := pins[repo.RepoID]
	var source string
	switch {
	case repo.Checkout != nil:
		source = "the run " + string(repo.Checkout.FromRun) + "'s recorded output"
	case repo.BaseBranch != nil:
		source = "the base branch " + string(*repo.BaseBranch)
	default:
		source = "the main branch " + string(repo.MainBranch)
	}
	fmt.Fprintf(b, "\n## Checkout\n\nYour checkout is at commit `%s`, from %s. Its own `.git` is writable.\n", commit, source)
	b.WriteString("\n## Protected paths\n\nThese paths are mounted read-only; changes to them fail the run:\n\n")
	for _, p := range job.Dev.Protected {
		if p == ".git" {
			continue // writable in the container; Faro never records it (see Checkout)
		}
		fmt.Fprintf(b, "- `%s`\n", p)
	}
	if len(job.Dev.ReadOnly) > 0 {
		b.WriteString("\nThese checkout paths matched one and are mounted read-only:\n\n")
		for _, p := range job.Dev.ReadOnly {
			fmt.Fprintf(b, "- `%s`\n", p)
		}
	}
	if len(job.Dev.CheckArgv) > 0 {
		argv, err := json.Marshal(job.Dev.CheckArgv)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "\n## Check\n\nRun the repository's own check until it passes: `%s`.\n", argv)
	}
	return nil
}

func (agentStage) Kind(job contract.Job) (contract.InvocationKind, error) {
	switch mode := job.Spec.Agent.Session.Mode; mode {
	case contract.AgentSpecSessionModeNew:
		return contract.InvocationKindInitial, nil
	case contract.AgentSpecSessionModeResume:
		return contract.InvocationKindResume, nil
	default:
		return "", errors.New("worker: unknown session mode " + string(mode))
	}
}

// deliverStage delivers an earlier result; it reads no prompt.
type deliverStage struct{}

func (deliverStage) Prompt(context.Context, contract.Job, Instructions, prepare.Pins) ([]byte, error) {
	return nil, nil
}

func (deliverStage) Kind(contract.Job) (contract.InvocationKind, error) {
	return contract.InvocationKindInitial, nil
}

// checkStage runs the repo contract's own check once; it reads no prompt.
type checkStage struct{}

func (checkStage) Prompt(context.Context, contract.Job, Instructions, prepare.Pins) ([]byte, error) {
	return nil, nil
}

func (checkStage) Kind(contract.Job) (contract.InvocationKind, error) {
	return contract.InvocationKindInitial, nil
}

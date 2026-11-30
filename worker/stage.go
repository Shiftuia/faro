package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// StageAdapter holds what differs between the stage kinds of a job. A new kind
// needs one.
type StageAdapter interface {
	// Prompt assembles what the stage's CLI reads, nil for a stage without one.
	Prompt(ctx context.Context, job contract.Job, instructions Instructions) ([]byte, error)
	// Env is what the stage adds to the environment of its CLI process.
	Env(job contract.Job) map[string]string
	// Output names the contract the stage's result satisfies.
	Output(job contract.Job) contract.OutputContract
	// Session is the CLI session of the job and the kind of its invocation.
	Session(job contract.Job) (*string, contract.InvocationKind, error)
}

// Instructions resolves the pinned role and stage text of an agent job.
type Instructions func(ctx context.Context, job contract.Job) (role, stage string, err error)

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
	default:
		return nil, errors.New("worker: unknown stage kind " + string(job.Kind))
	}
}

// agentStage runs a CLI agent under a role.
type agentStage struct{}

// Prompt keeps one order: the stage preamble, the role's instructions, the
// stage's, the task with its acceptance criteria, and the typed stage inputs.
func (agentStage) Prompt(ctx context.Context, job contract.Job, instructions Instructions) ([]byte, error) {
	agent := job.Spec.Agent
	role, stage, err := instructions(ctx, job)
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
	fmt.Fprintf(&b, "Finish with exactly one result that satisfies the output contract %s.\n\n", agent.OutputContract)
	fmt.Fprintf(&b, "%s\n\n%s\n\n", role, stage)
	fmt.Fprintf(&b, "# Task %d: %s\n\n%s\n\n## Acceptance criteria\n\n", agent.Task.Seq, agent.Task.Title, agent.Task.BriefMD)
	for _, item := range agent.Task.Acceptance {
		fmt.Fprintf(&b, "AC-%d: %s\n", item.N, item.Text)
	}
	fmt.Fprintf(&b, "\n## Stage inputs\n\n```json\n%s\n```\n", inputs)
	return []byte(b.String()), nil
}

func (agentStage) Env(job contract.Job) map[string]string {
	return map[string]string{"CLAUDE_CONFIG_DIR": string(job.Spec.Agent.AccountHome)}
}

func (agentStage) Output(job contract.Job) contract.OutputContract {
	return job.Spec.Agent.OutputContract
}

func (agentStage) Session(job contract.Job) (*string, contract.InvocationKind, error) {
	session := job.Spec.Agent.Session
	switch session.Mode {
	case contract.AgentSpecSessionModeNew:
		return optionalHandle(session.SessionID), contract.InvocationKindInitial, nil
	case contract.AgentSpecSessionModeResume:
		return optionalHandle(session.SessionID), contract.InvocationKindResume, nil
	default:
		return nil, "", errors.New("worker: unknown session mode " + string(session.Mode))
	}
}

// deliverStage delivers an earlier result; it reads no prompt.
type deliverStage struct{}

func (deliverStage) Prompt(context.Context, contract.Job, Instructions) ([]byte, error) {
	return nil, nil
}

func (deliverStage) Env(contract.Job) map[string]string { return map[string]string{} }

func (deliverStage) Output(contract.Job) contract.OutputContract {
	return contract.OutputContractFaroDeliveryV1
}

func (deliverStage) Session(contract.Job) (*string, contract.InvocationKind, error) {
	return nil, contract.InvocationKindInitial, nil
}

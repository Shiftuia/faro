package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An agent prompt is built only on the role's own instructions: when they cannot be had (the role's skills refused
// to install into the run's CLI dir, for one), Prepare fails there and the run never gets a prompt or a job.json.
func TestAgentPromptFailsWhenItsRoleInstructionsDo(t *testing.T) {
	refused := errors.New("roles: skills is a symlink")
	job := contract.Job{Spec: contract.JobSpec{Agent: &contract.AgentSpec{Role: "research"}}}
	prompt, err := agentStage{}.Prompt(t.Context(), job, func(context.Context, contract.Job) (string, error) {
		return "", refused
	}, nil, nil)
	if !errors.Is(err, refused) || prompt != nil {
		t.Errorf("Prompt = (%q, %v), want no prompt and the instructions' own error", prompt, err)
	}
}

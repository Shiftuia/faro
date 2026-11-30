package step9_test

import (
	"context"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const productionBinding = false

// This stub is only reachable on the pre-implementation tree.
type absentProcess struct{}

func (absentProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{Pid: 901, PidStartTime: 1234, BootID: "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b"}, nil
}

func (absentProcess) Run(context.Context, worker.Invocation) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, errRunnerUnavailable
}

func bind() binding {
	process := absentProcess{}
	return binding{process: process, run: func(ctx context.Context, in worker.Invocation, _, _ string) (candidate, error) {
		_, err := process.Run(ctx, in)
		return candidate{}, err
	}}
}

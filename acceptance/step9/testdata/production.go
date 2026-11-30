package step9_test

import (
	"context"

	"github.com/Shiftuia/faro/adapters/claude"
	"github.com/Shiftuia/faro/worker"
)

const productionBinding = true

func bind() binding {
	process := claude.New()
	return binding{process: process, run: func(ctx context.Context, in worker.Invocation, runnerID, credentials string) (candidate, error) {
		in.RunnerID, in.CredentialMode = runnerID, credentials
		got, err := process.Run(ctx, in)
		out := candidate{InvocationResult: got, session: got.SessionID}
		for _, warning := range got.Warnings {
			if warning.Window == "seven_day" {
				reset := warning.ResetsAt
				out.sevenDayReset = &reset
			}
		}
		return out, err
	}}
}

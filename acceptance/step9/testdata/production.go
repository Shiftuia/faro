package step9_test

import (
	"context"
	"runtime"

	"github.com/Shiftuia/faro/adapters/claude"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const productionBinding = true

// The production identity reads Linux procfs. Keep the production Run and
// transcript methods on macOS by substituting only that identity call.
type macOSProcess struct{ *claude.Runner }

func (macOSProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{
		Pid: 901, PidStartTime: 1234, BootID: "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b",
	}, nil
}

func bind() binding {
	runner := claude.New()
	var process worker.Process = runner
	if runtime.GOOS == "darwin" {
		process = macOSProcess{runner}
	}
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

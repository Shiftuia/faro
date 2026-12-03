package step9_test

import (
	"context"
	"runtime"

	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// macOSProcess keeps the production host turns on macOS, where the payload
// identity cannot read Linux procfs, by substituting only that identity call.
type macOSProcess struct{ worker.HostProcess }

func (macOSProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{
		Pid: 901, PidStartTime: 1234, BootID: "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b",
	}, nil
}

// bind is the production composition of a payload without a container: the
// host process and the Claude CLI runner, selected by the route's cli.
func bind() binding {
	var process worker.Process = worker.HostProcess{}
	if runtime.GOOS == "darwin" {
		process = macOSProcess{}
	}
	runner := claudecli.New()
	return binding{
		process: process,
		runners: map[contract.CLI]worker.Runner{contract.CLISubscription: runner},
		run: func(ctx context.Context, in worker.Invocation) (candidate, error) {
			if in.Runner == nil {
				in.Runner = runner
			}
			got, err := process.Run(ctx, in)
			out := candidate{InvocationResult: got, session: got.SessionID}
			for _, warning := range got.Warnings {
				if warning.Window == "seven_day" {
					reset := warning.ResetsAt
					out.sevenDayReset = &reset
				}
			}
			return out, err
		},
	}
}

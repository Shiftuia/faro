// This subprocess probes the worker and stream runner against Step 9's fake executable.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worker"
)

func main() {
	if len(os.Args) != 4 || os.Args[1] != "worker" || os.Args[2] != "exec" {
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	payload := worker.New(worker.Dependencies{
		Process: worker.HostProcess{}, Now: time.Now, Rules: task.ResultViolations,
		Runners: map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New()},
	})
	if err := payload.Exec(ctx, os.Args[3]); err != nil && !errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

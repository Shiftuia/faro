//go:build !linux

package main

import (
	"context"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// hostPorts: per-run rootless container isolation is a Linux adapter
// (ADR 0026); this platform keeps the unbuilt stub, which keeps the daemon
// to serving reads and intake with nothing scheduled (status: "a macOS
// process runtime is not yet proven as an adapter").
func hostPorts(contract.Config) (worker.Systemd, worker.AgentRuntime, error) {
	return unbuilt{}, nil, nil
}

// agentContainerRuntime: no container isolation exists on this platform; the
// payload runs its CLI directly through Process, exactly as before step 10b.
func agentContainerRuntime(string) (worker.AgentRuntime, error) {
	return nil, nil
}

// serveModelProxy is never reached: hostPorts above never returns a
// non-nil AgentRuntime on this platform, so the caller never adds this.
func serveModelProxy() serving {
	return func(ctx context.Context, _ *engine.Engine) (loop, error) {
		return func(context.Context) error { <-ctx.Done(); return nil }, nil
	}
}

//go:build !linux

package main

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// hostPorts: per-run rootless container isolation is a Linux adapter
// (ADR 0026); this platform keeps the unbuilt stub, which keeps the daemon
// to serving reads and intake with nothing scheduled: a macOS process
// runtime is not yet proven as an adapter.
func hostPorts(contract.Config) (worker.Systemd, worker.AgentRuntime, error) {
	return unbuilt{}, nil, nil
}

// agentContainerRuntime: no container isolation exists on this platform; the
// payload runs its CLI directly through Process.
func agentContainerRuntime(string) (worker.AgentRuntime, error) {
	return nil, nil
}

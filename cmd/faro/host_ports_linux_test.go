//go:build linux

package main

import (
	"math"
	"testing"
	"time"

	"github.com/Shiftuia/faro/adapters/systemd"
	"github.com/Shiftuia/faro/contract"
)

// The daemon's systemd port is bound by timeouts.systemd_s and carries the
// git settings every unit needs, never a container's identity; a count of
// seconds time.Duration cannot hold is refused rather than wrapped (INV-3).
func TestHostPortsBindTheSystemdPortToItsConfiguredTimeout(t *testing.T) {
	ports := func(systemdS int) (*systemd.Systemd, error) {
		cfg := contract.Config{Broker: contract.ConfigBrokerHostres}
		cfg.Server.DataDir = contract.AbsPath(t.TempDir())
		cfg.Timeouts.SystemdS, cfg.Timeouts.GitS, cfg.Timeouts.GitFetchS = systemdS, 17, 23
		port, _, err := hostPorts(cfg)
		if err != nil {
			return nil, err
		}
		return port.(*systemd.Systemd), nil
	}
	port, err := ports(7)
	fixtureMust(t, err)
	if port.Timeout != 7*time.Second {
		t.Errorf("systemd port timeout = %s, want timeouts.systemd_s 7s", port.Timeout)
	}
	if port.Env[gitSEnv] != "17" || port.Env[gitFetchSEnv] != "23" {
		t.Errorf("systemd port environment %v lacks the git timeouts", port.Env)
	}
	for _, identity := range []string{"FARO_MODEL_PROXY_SOCKET", "FARO_DAEMON_INSTANCE_ID", "FARO_DEPLOYMENT_ID"} {
		if _, ok := port.Env[identity]; ok {
			t.Errorf("systemd port environment carries the container identity %s", identity)
		}
	}
	maxSeconds := int(math.MaxInt64 / int64(time.Second))
	if _, err := ports(maxSeconds); err != nil {
		t.Errorf("the largest timeouts.systemd_s a time.Duration holds was refused: %v", err)
	}
	for _, overflow := range []int{maxSeconds + 1, math.MaxInt64} {
		if port, err := ports(overflow); err == nil {
			t.Errorf("timeouts.systemd_s=%d was accepted with timeout %s", overflow, port.Timeout)
		}
	}
}

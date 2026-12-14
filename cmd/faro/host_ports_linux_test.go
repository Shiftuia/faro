//go:build linux

package main

import (
	"encoding/json"
	"maps"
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

// Task 17709: the payload reads no config (ADR 0031), so the daemon hands every unit the configured nodes as one
// JSON object of node id to ssh alias in FARO_NODES, which the payload resolves a check's placement through; with
// no node configured the variable is absent.
func TestHostPortsCarryTheConfiguredNodesToEveryUnit(t *testing.T) {
	cfg := contract.Config{Broker: contract.ConfigBrokerHostres}
	cfg.Server.DataDir = contract.AbsPath(t.TempDir())
	cfg.Timeouts.SystemdS, cfg.Timeouts.GitS, cfg.Timeouts.GitFetchS = 7, 17, 23
	port, _, err := hostPorts(cfg)
	fixtureMust(t, err)
	if v, ok := port.(*systemd.Systemd).Env["FARO_NODES"]; ok {
		t.Errorf("without nodes the unit environment carries FARO_NODES=%q", v)
	}
	cfg.Nodes = []contract.NodeRow{
		{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432},
		{ID: "n=2,x", Ssh: "faro@nuc.lan", CPUTokens: 4, MemMiB: 8192},
	}
	port, _, err = hostPorts(cfg)
	fixtureMust(t, err)
	raw, ok := port.(*systemd.Systemd).Env["FARO_NODES"]
	if !ok {
		t.Fatal("the unit environment carries no FARO_NODES with nodes configured")
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("FARO_NODES=%q is no JSON object: %v", raw, err)
	}
	if want := map[string]string{"mini": "mini-lan", "n=2,x": "faro@nuc.lan"}; !maps.Equal(got, want) {
		t.Errorf("FARO_NODES = %v, want %v", got, want)
	}
}

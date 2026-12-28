package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/worker"
)

// nodesEnv carries the configured nodes to every unit (ADR 0031): one JSON object of node id to the ssh alias
// its config row names. A JSON object because an id is any key, `=` and `,` included. Unset means no node.
const nodesEnv = "FARO_NODES"

// nodesEnvValue is cfg's [[nodes]] as the unit environment's value; empty when there is none.
func nodesEnvValue(cfg contract.Config) (string, error) {
	if len(cfg.Nodes) == 0 {
		return "", nil
	}
	aliases := make(map[string]string, len(cfg.Nodes))
	for _, n := range cfg.Nodes {
		aliases[string(n.ID)] = string(n.Ssh)
	}
	raw, err := json.Marshal(aliases)
	return string(raw), err
}

// nodesFromEnv is the node id to alias map the unit environment carries; nil when unset.
func nodesFromEnv() (map[string]string, error) {
	raw := os.Getenv(nodesEnv)
	if raw == "" {
		return nil, nil
	}
	var nodes map[string]string
	if err := json.Unmarshal([]byte(raw), &nodes); err != nil {
		return nil, fmt.Errorf("faro: %s: %w", nodesEnv, err)
	}
	return nodes, nil
}

// placedSandbox runs a check in the sandbox its job's placement names: the host's own, or the node's.
type placedSandbox struct {
	host  worker.Sandbox
	nodes map[string]string
	node  func(alias string) worker.Sandbox
}

var _ worker.Sandbox = placedSandbox{}

// newPlacedSandbox is nil when there is neither a host sandbox nor a node, else the sandbox that follows each
// job's placement: even with no node configured, so a check admitted on a node since removed from the config
// fails to spawn and is placed again, never runs on the host inside the small remote-check share.
func newPlacedSandbox(host worker.Sandbox, nodes map[string]string, gitTimeout time.Duration) worker.Sandbox {
	if host == nil && len(nodes) == 0 {
		return nil
	}
	return placedSandbox{host: host, nodes: nodes, node: func(alias string) worker.Sandbox {
		return podman.NewNodeSandbox(alias, gitTimeout)
	}}
}

func (p placedSandbox) RunCommand(ctx context.Context, spec worker.CommandSpec) (worker.CommandResult, error) {
	placement := spec.Job.Placement
	if placement == nil || *placement == node.Host {
		if p.host == nil {
			return worker.CommandResult{}, errors.New("faro: no sandbox on this platform")
		}
		return p.host.RunCommand(ctx, spec)
	}
	// A node removed from the config since the run was admitted: the run fails to spawn, which is retried and
	// placed again.
	alias, ok := p.nodes[string(*placement)]
	if !ok {
		return worker.CommandResult{}, fmt.Errorf("faro: placement %q names no configured node", *placement)
	}
	return p.node(alias).RunCommand(ctx, spec)
}

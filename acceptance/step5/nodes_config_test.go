package step5_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 17707 (remote check placement): `[[nodes]]` rows (id, ssh, cpu_tokens, mem_mib) are validated like the rest of
// faro.toml. With at least one node config needs `[capacity.remote-check]`, the host share of a check placed on a
// node; node ids are unique and never `host`, the placement naming faro's own host; limits.node_min_free_disk_mib
// defaults to 20 GiB. Zero nodes is the config of today.

const nodesTOML = `
[[nodes]]
id = "mini"
ssh = "mini-lan"
cpu_tokens = 8
mem_mib = 18432

[[nodes]]
id = "spare"
ssh = "spare-lan"
cpu_tokens = 4
mem_mib = 8192
`

const remoteCheckTOML = `
[capacity.remote-check]
cpu_tokens = 1
mem_mib = 512
`

func withNodesTOML(t *testing.T, nodes, capacity string) string {
	t.Helper()
	return replace(t, toml(t, t.TempDir()), "[capacity.agent]", strings.TrimSpace(capacity)+"\n\n[capacity.agent]") + nodes
}

// withTopKey puts one top-level line before src's first table.
func withTopKey(src, line string) string {
	return line + "\n" + src
}

func TestConfigLoadsNodesWithTheRemoteCheckRow(t *testing.T) {
	cfg, err := load(t, withNodesTOML(t, nodesTOML, remoteCheckTOML))
	check(t, err)
	equal(t, len(cfg.Nodes), 2)
	equal(t, cfg.Nodes[0], contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432})
	equal(t, cfg.Nodes[1].ID, contract.Key("spare"))
	equal(t, cfg.Capacity["remote-check"], contract.CapacityRow{CPUTokens: 1, MemMiB: 512})
	equal(t, cfg.Limits.NodeMinFreeDiskMiB, 20480)

	cfg, err = load(t, replace(t, withNodesTOML(t, nodesTOML, remoteCheckTOML), "[limits]", "[limits]\nnode_min_free_disk_mib = 4096"))
	check(t, err)
	equal(t, cfg.Limits.NodeMinFreeDiskMiB, 4096)
}

func TestConfigWithoutNodesIsUnchanged(t *testing.T) {
	cfg, err := load(t, toml(t, t.TempDir()))
	check(t, err)
	equal(t, len(cfg.Nodes), 0)
	equal(t, cfg.Limits.NodeMinFreeDiskMiB, 20480)
	if _, ok := cfg.Capacity["remote-check"]; ok {
		t.Fatal("a config without nodes acquired a remote-check capacity row")
	}
}

func TestConfigRefusesUnusableNodes(t *testing.T) {
	for _, tc := range []struct {
		name, nodes, capacity, names string
	}{
		{"nodes without the remote-check row", nodesTOML, "", "remote-check"},
		{"a duplicate node id", nodesTOML + "\n[[nodes]]\nid = \"mini\"\nssh = \"other\"\ncpu_tokens = 2\nmem_mib = 2048\n", remoteCheckTOML, "mini"},
		{"the reserved id host", "\n[[nodes]]\nid = \"host\"\nssh = \"h\"\ncpu_tokens = 2\nmem_mib = 2048\n", remoteCheckTOML, "host"},
		{"zero cpu tokens", strings.Replace(nodesTOML, "cpu_tokens = 8", "cpu_tokens = 0", 1), remoteCheckTOML, "cpu_tokens"},
		{"no ssh alias", strings.Replace(nodesTOML, "ssh = \"mini-lan\"\n", "", 1), remoteCheckTOML, "ssh"},
		{"an unknown node key", strings.Replace(nodesTOML, "mem_mib = 18432", "mem_mib = 18432\nlabels = [\"gpu\"]", 1), remoteCheckTOML, "nodes"},
		{"an ssh alias with a space", strings.Replace(nodesTOML, "\"mini-lan\"", "\"mini lan\"", 1), remoteCheckTOML, "ssh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, withNodesTOML(t, tc.nodes, tc.capacity))
			if err == nil {
				t.Fatalf("config with %s loads", tc.name)
			}
			if !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("refusal %q does not name %q", err, tc.names)
			}
		})
	}
}

// AC-1, AC-2: a capacity row may ask for 0 cpu_tokens (such as remote-check's host share);
// negative cpu_tokens and zero mem_mib stay refused.
func TestConfigLoadsZeroCPUTokenCapacityRow(t *testing.T) {
	zeroRemote := strings.Replace(remoteCheckTOML, "cpu_tokens = 1", "cpu_tokens = 0", 1)
	src := replace(t, withNodesTOML(t, nodesTOML, zeroRemote), "[capacity.light]\ncpu_tokens = 1", "[capacity.light]\ncpu_tokens = 0")
	cfg, err := load(t, src)
	check(t, err)
	equal(t, cfg.Capacity["remote-check"], contract.CapacityRow{CPUTokens: 0, MemMiB: 512})
	equal(t, cfg.Capacity["light"], contract.CapacityRow{CPUTokens: 0, MemMiB: 512})

	for _, tc := range []struct {
		name, capTOML, names string
	}{
		{"negative cpu tokens", strings.Replace(remoteCheckTOML, "cpu_tokens = 1", "cpu_tokens = -1", 1), "cpu_tokens"},
		{"zero cpu tokens and zero memory", "[capacity.remote-check]\ncpu_tokens = 0\nmem_mib = 0\n", "mem_mib"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, withNodesTOML(t, nodesTOML, tc.capTOML))
			if err == nil {
				t.Fatalf("config with %s loads", tc.name)
			}
			if !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("refusal %q does not name %q", err, tc.names)
			}
		})
	}
}

// Task 124767, AC-1: check_executors is the order a check tries the host and the nodes in; without it the config states
// none and the nodes come first. It names the host and every node exactly once, so no executor drops out unnoticed.
func TestConfigLoadsTheOrderAChecksExecutorsAreTriedIn(t *testing.T) {
	cfg, err := load(t, withNodesTOML(t, nodesTOML, remoteCheckTOML))
	check(t, err)
	equal(t, len(cfg.CheckExecutors), 0)

	cfg, err = load(t, withTopKey(withNodesTOML(t, nodesTOML, remoteCheckTOML), `check_executors = ["spare", "host", "mini"]`))
	check(t, err)
	equal(t, fmt.Sprint(cfg.CheckExecutors), "[spare host mini]")

	cfg, err = load(t, withTopKey(toml(t, t.TempDir()), `check_executors = ["host"]`))
	check(t, err)
	equal(t, fmt.Sprint(cfg.CheckExecutors), "[host]")

	for _, tc := range []struct{ name, line, names string }{
		{"the host missing", `["mini", "spare"]`, "host"},
		{"a node missing", `["mini", "host"]`, "spare"},
		{"an executor no node row names", `["mini", "spare", "gone", "host"]`, "gone"},
		{"an executor named twice", `["mini", "spare", "mini", "host"]`, "mini"},
		{"none", `[]`, "check_executors"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, withTopKey(withNodesTOML(t, nodesTOML, remoteCheckTOML), "check_executors = "+tc.line))
			if err == nil {
				t.Fatalf("config with check_executors %s loads", tc.line)
			}
			if !strings.Contains(err.Error(), tc.names) || !strings.Contains(err.Error(), "check_executors") {
				t.Fatalf("refusal %q does not name check_executors and %q", err, tc.names)
			}
		})
	}
}

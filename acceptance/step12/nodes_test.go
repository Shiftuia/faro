package step12_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	nodes "github.com/Shiftuia/faro/core/node"
)

// Task 17707 (remote check placement), AC-2: GET /v1/nodes and `faro nodes` show each node's status, faro-used vs
// total capacity, running checks and probe facts. The engine owns node health: SetNodeProber wires the nodes.Prober
// port (the composition root wires the remote-execution adapter, tests a fake), ProbeNodes is one maintenance tick
// over every configured node, and NodeBook is the one current nodes.Book. The read API takes that book through
// ReadDeps.Nodes and adds the check runs placed on each node from its own read transaction (nodes.Book.Statuses);
// without ReadDeps.Nodes every configured node is not_probed.

const schemaNodes = "faro/api-read.v1#/$defs/nodes"

// probeFake is the nodes.Prober test fake: facts per node id, an unlisted node unreachable; it counts its calls.
type probeFake struct {
	facts map[contract.Key]nodes.Facts
	asked []contract.Key
}

func (p *probeFake) Probe(_ context.Context, n contract.NodeRow) (nodes.Facts, error) {
	p.asked = append(p.asked, n.ID)
	if f, ok := p.facts[n.ID]; ok {
		return f, nil
	}
	return nodes.Facts{}, errors.New("unreachable")
}

// nodesFixture is the step12 fixture with two nodes and the remote-check capacity row.
func nodesFixture(t *testing.T) *fixture {
	t.Helper()
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	cfg.Nodes = []contract.NodeRow{
		{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432},
		{ID: "spare", Ssh: "spare-lan", CPUTokens: 4, MemMiB: 8192},
	}
	cfg.Capacity = contract.ConfigCapacity{"agent": cfg.Capacity["agent"], "light": cfg.Capacity["light"],
		"remote-check": {CPUTokens: 1, MemMiB: 512}}
	cfg.Limits.NodeMinFreeDiskMiB = 20480
	return setupWithDeclarations(t, cfg, map[string][]byte{"research.json": shipped.WorkType(t, "research")})
}

func TestNodesReadShowsEachNodesHealthCapacityAndProbeFacts(t *testing.T) {
	f := nodesFixture(t)
	now := instant(minute)
	e := f.engine(func() time.Time { return now })
	probe := &probeFake{facts: map[contract.Key]nodes.Facts{
		"mini": {RuntimeOK: true, Loadavg1M: "2.5", MemAvailableMiB: 15000, DiskFreeMiB: 120000},
	}}
	e.SetNodeProber(probe)
	must(t, e.ProbeNodes(t.Context()))
	want(t, encoded(t, probe.asked), `["mini","spare"]`)

	h := f.reads(func() time.Time { return now.Add(30 * time.Second) }, func(d *api.ReadDeps) { d.Nodes = e.NodeBook })
	doc := read(t, h, "/v1/nodes", schemaNodes)
	want(t, doc["schema"], any("faro.api.v1.nodes"))
	quotaInstant(t, "computed_at", doc["computed_at"], plus(90*time.Second))
	want(t, names(t, doc["nodes"], "id"), `["mini","spare"]`)

	mini := find(t, doc["nodes"], "id", "mini")
	want(t, mini["status"], any("ok"))
	want(t, mini["reason"], nil)
	want(t, integer(t, mini["cpu_tokens"]), 8)
	want(t, integer(t, mini["cpu_tokens_used"]), 0)
	want(t, integer(t, mini["mem_mib"]), 18432)
	want(t, integer(t, mini["mem_mib_used"]), 0)
	want(t, len(list(t, mini["checks"])), 0)
	want(t, canon(t, []byte(encoded(t, mini["loadavg_1m"]))), "2.5")
	want(t, integer(t, mini["mem_available_mib"]), 15000)
	want(t, integer(t, mini["disk_free_mib"]), 120000)
	quotaInstant(t, "mini last_seen", mini["last_seen"], minute)

	spare := find(t, doc["nodes"], "id", "spare")
	want(t, spare["status"], any("unhealthy"))
	want(t, spare["reason"], any("unreachable"))
	want(t, integer(t, spare["cpu_tokens"]), 4)
	for _, k := range []string{"loadavg_1m", "mem_available_mib", "disk_free_mib", "last_seen"} {
		if spare[k] != nil {
			t.Errorf("spare %s = %v, want null before a probe reaches it", k, spare[k])
		}
	}

	// A good probe clears the unreachable node on the next tick.
	probe.facts["spare"] = nodes.Facts{RuntimeOK: true, Loadavg1M: "0", MemAvailableMiB: 7000, DiskFreeMiB: 50000}
	now = instant(plus(2 * time.Minute))
	must(t, e.ProbeNodes(t.Context()))
	spare = find(t, read(t, h, "/v1/nodes", schemaNodes)["nodes"], "id", "spare")
	want(t, spare["status"], any("ok"))
	quotaInstant(t, "spare last_seen", spare["last_seen"], plus(2*time.Minute))
}

func TestNodesReadBeforeAnyProbeAndWithoutNodes(t *testing.T) {
	f := nodesFixture(t)
	doc := read(t, f.reads(at(minute)), "/v1/nodes", schemaNodes)
	for _, n := range list(t, doc["nodes"]) {
		want(t, n.(object)["status"], any("unhealthy"))
		want(t, n.(object)["reason"], any("not_probed"))
	}
	want(t, names(t, doc["nodes"], "id"), `["mini","spare"]`)

	plain := setup(t)
	want(t, len(list(t, read(t, plain.reads(at(minute)), "/v1/nodes", schemaNodes)["nodes"])), 0)
}

// GET /v1/nodes takes no query parameter: any is 422 schema_invalid (read auth is TestReadAuthAndSchemas').
func TestNodesReadRefusesQueryParameters(t *testing.T) {
	f := nodesFixture(t)
	h := f.reads(at(minute))
	for _, q := range []string{"?node=mini", "?", "?x"} {
		refuse(t, h, "/v1/nodes"+q, "Bearer "+token, http.StatusUnprocessableEntity, "schema_invalid")
	}
}

// `faro nodes` prints GET /v1/nodes unchanged; any argument is a usage error that sends nothing and exits 2.
func TestCLINodesPrintsTheNodesRead(t *testing.T) {
	f := nodesFixture(t)
	e := f.engine(at(minute))
	e.SetNodeProber(&probeFake{facts: map[contract.Key]nodes.Facts{
		"spare": {RuntimeOK: false, Loadavg1M: "0.5", MemAvailableMiB: 7000, DiskFreeMiB: 50000},
	}})
	must(t, e.ProbeNodes(t.Context()))
	reads := f.reads(at(minute), func(d *api.ReadDeps) { d.Nodes = e.NodeBook })
	l := &loopback{h: reads}

	status, out, errOut := run(t, l, token, "nodes")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method+" "+l.seen[0].path, "GET /v1/nodes")
	want(t, canon(t, []byte(out)), canon(t, get(t, reads, "/v1/nodes", token).Body.Bytes()))
	if !strings.Contains(out, "runtime_failed") || !strings.Contains(out, "unreachable") {
		t.Fatalf("faro nodes printed %q, want both nodes' reasons", out)
	}

	for _, args := range [][]string{{"nodes", "mini"}, {"nodes", "--all"}} {
		l.seen = nil
		status, _, errOut := run(t, l, token, args...)
		if status != 2 || errOut == "" || len(l.seen) != 0 {
			t.Errorf("faro %s: status %d, stderr %q, %d requests; want a usage error sending nothing",
				strings.Join(args, " "), status, errOut, len(l.seen))
		}
	}
}

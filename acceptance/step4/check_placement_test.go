package step4_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
)

// Task 17707 (remote check placement), AC-1: with a node configured, a waiting check run is placed on a node when
// it fits, else on the host when host capacity is free now, else it waits with a visible reason; with zero nodes
// behaviour is unchanged. Task 24524, AC-1: when no node can take the check (none placeable, or none whose totals fit
// its whole need), it is admitted without placement, whatever HostBusy says, so its host request waits in the broker
// without bound instead of asking to be granted now. The queue decides placement on every pass while the check
// waits, from the snapshot alone:
//   - Snapshot.Config.Nodes are the configured nodes (totals, config order);
//   - Snapshot.PlaceableNodes are the node ids the node health owner reports ok now; a configured node not listed
//     (unhealthy, or never probed) takes no check;
//   - Snapshot.HostBusy says the host has no capacity free for a check now (a grant-now request was declined and
//     nothing has freed since); its zero value is the behaviour without nodes;
//   - Run.Need is a check run's whole need (its stage's capacity row) and Run.Placement where a non-waiting check
//     runs ("host" or a node id; empty without nodes).
// A node's use is the sum of the needs of the non-waiting check runs placed on it. The first node in config order
// that fits the whole need (cpu_tokens and mem_mib) wins; the admitted payload names the placement, which the start
// job carries. A placement of host (a grant-now request) happens only while some placeable node's totals fit the
// whole need, so the check has somewhere else to go when the host declines.

// node is a configured node row.
func nodeRow(id contract.Key, cpuTokens, memMiB int) contract.NodeRow {
	return contract.NodeRow{ID: id, Ssh: id + "-alias", CPUTokens: cpuTokens, MemMiB: memMiB}
}

// withNodes is the example config with the given nodes and the remote-check capacity row nodes need.
func withNodes(t *testing.T, nodes ...contract.NodeRow) queue.Snapshot {
	t.Helper()
	s := snapshot(t)
	s.Config.Nodes = nodes
	s.Config.Capacity = contract.ConfigCapacity{}
	for k, v := range example[contract.Config](t, "config.example").Capacity {
		s.Config.Capacity[k] = v
	}
	s.Config.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
	return s
}

// check is check run n needing cpuTokens and memMiB, in state; a non-waiting one runs at placement.
func check(n int, state contract.ActiveStageRunState, cpuTokens, memMiB int, placement contract.Key) queue.Run {
	r := run(n, "check", state)
	r.Need = queue.Need{CPUTokens: cpuTokens, MemMiB: memMiB}
	r.Placement = placement
	return r
}

// admittedAt requires the decision to admit run n of its task and returns the payload's placement ("" when absent).
func admittedAt(t *testing.T, d *queue.Decision, waits queue.WaitMap, n int) contract.Key {
	t.Helper()
	decision(t, d, waits, "stage_run.admitted", id(1000+n), ptr(id(n)))
	p, ok := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if !ok {
		t.Fatalf("admitted payload is %T", d.Payload)
	}
	if p.Route != nil || p.RepoLease != nil {
		t.Fatalf("a check admission carries route %+v and repo lease %+v, want neither", p.Route, p.RepoLease)
	}
	if p.Placement == nil {
		return ""
	}
	if *p.Placement == "" {
		t.Fatal("admitted placement is an empty string, want absent or a placement")
	}
	return *p.Placement
}

// unplaced is an admission without placement: the host, waiting in the broker without bound.
const unplaced contract.Key = "(none)"

// TestCheckPlacementPrefersAFittingNodeThenTheHostNowThenWaits is the placement rule as a table over snapshots.
func TestCheckPlacementPrefersAFittingNodeThenTheHostNowThenWaits(t *testing.T) {
	const waiting = 1
	for _, tc := range []struct {
		name      string
		nodes     []contract.NodeRow
		placeable []contract.Key
		hostBusy  bool
		need      [2]int
		running   []queue.Run
		want      contract.Key // "" means it waits check_capacity, unplaced an admission without placement
		holders   []contract.UUID
	}{
		{name: "an idle node that fits", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{6, 7168}, want: "mini"},
		{name: "a node even while the host is free", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			hostBusy: false, need: [2]int{4, 4096}, want: "mini"},
		{name: "the first fitting node in config order", nodes: []contract.NodeRow{nodeRow("small", 2, 4096), nodeRow("mini", 8, 18432), nodeRow("big", 16, 65536)},
			placeable: []contract.Key{"big", "mini", "small"}, need: [2]int{4, 4096}, want: "mini"},
		{name: "the host now when the fitting node is full", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{4, 4096}, running: []queue.Run{check(3, "running", 6, 4096, "mini")}, want: "host"},
		{name: "the host now when the fitting node's memory is full", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{2, 8192}, running: []queue.Run{check(3, "running", 2, 12288, "mini")}, want: "host"},
		{name: "no placement when no node's tokens could ever fit", nodes: []contract.NodeRow{nodeRow("mini", 4, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{6, 4096}, want: unplaced},
		{name: "no placement when no node's memory could ever fit", nodes: []contract.NodeRow{nodeRow("mini", 8, 4096)}, placeable: []contract.Key{"mini"},
			need: [2]int{4, 7168}, want: unplaced},
		{name: "no placement when the only node is not placeable", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)},
			need: [2]int{4, 4096}, want: unplaced},
		{name: "no placement and no wait for a busy host when no node could take the check", nodes: []contract.NodeRow{nodeRow("mini", 4, 18432)},
			placeable: []contract.Key{"mini"}, hostBusy: true, need: [2]int{6, 4096}, want: unplaced},
		{name: "no placement and no wait for a busy host when no node is placeable", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)},
			hostBusy: true, need: [2]int{4, 4096}, running: []queue.Run{check(3, "running", 6, 7168, "host")}, want: unplaced},
		{name: "a node too small is no reason to try the host now", nodes: []contract.NodeRow{nodeRow("small", 2, 4096), nodeRow("mini", 8, 18432)},
			placeable: []contract.Key{"small"}, need: [2]int{4, 4096}, want: unplaced},
		{name: "a wait naming the checks that hold capacity", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			hostBusy: true, need: [2]int{4, 4096},
			running: []queue.Run{check(3, "running", 6, 7168, "mini"), check(4, "starting", 6, 7168, "host")},
			want:    "", holders: []contract.UUID{id(3), id(4)}},
		{name: "a node a host-placed check leaves free", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			hostBusy: true, need: [2]int{8, 18432}, running: []queue.Run{check(3, "running", 6, 7168, "host")}, want: "mini"},
		{name: "the second node when the first is full", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432), nodeRow("spare", 4, 8192)},
			placeable: []contract.Key{"mini", "spare"}, hostBusy: true, need: [2]int{4, 4096},
			running: []queue.Run{check(3, "running", 6, 4096, "mini")}, want: "spare"},
		{name: "a stopping check still holds its node", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{4, 4096}, running: []queue.Run{check(3, "stopping", 6, 4096, "mini")}, want: "host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := withNodes(t, tc.nodes...)
			s.PlaceableNodes = tc.placeable
			s.HostBusy = tc.hostBusy
			s.Runs[id(waiting)] = check(waiting, "waiting", tc.need[0], tc.need[1], "")
			for i, r := range tc.running {
				s.Runs[id(3+i)] = r
			}
			d, waits := evaluate(t, s)
			if tc.want == unplaced {
				equal(t, "placement", admittedAt(t, d, waits, waiting), contract.Key(""))
				return
			}
			if tc.want != "" {
				equal(t, "placement", admittedAt(t, d, waits, waiting), tc.want)
				return
			}
			if d != nil {
				t.Fatalf("decided %s %+v, want the check to wait", d.Event.Kind, d.Payload)
			}
			w := waitFor(t, waits, id(waiting), contract.WaitKindCheckCapacity)
			holders := tc.holders
			if holders == nil {
				holders = []contract.UUID{}
			}
			equal(t, "check_capacity holders", w.Holders, holders)
			equal(t, "waits", len(waits[id(waiting)]), 1)
		})
	}
}

// TestTwoFourTokenChecksShareAnEightTokenNode: the first 4-token check takes the node, the second still fits beside
// it, and a third finds the node full, so it goes to the host when that is free and waits when it is not.
func TestTwoFourTokenChecksShareAnEightTokenNode(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	s.Runs[id(2)] = check(2, "waiting", 4, 4096, "")
	d, waits := evaluate(t, s)
	equal(t, "first placement", admittedAt(t, d, waits, 1), contract.Key("mini"))
	if len(waits[id(2)]) != 0 {
		t.Fatalf("second check waits %v in the pass that places the first; the node still fits it", waits[id(2)])
	}

	s.Runs[id(1)] = check(1, "starting", 4, 4096, "mini")
	d, waits = evaluate(t, s)
	equal(t, "second placement", admittedAt(t, d, waits, 2), contract.Key("mini"))

	s.Runs[id(2)] = check(2, "running", 4, 4096, "mini")
	s.Runs[id(3)] = check(3, "waiting", 4, 4096, "")
	d, waits = evaluate(t, s)
	equal(t, "third placement on a full node", admittedAt(t, d, waits, 3), contract.Key("host"))

	s.HostBusy = true
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("decided %s, want the third check to wait while the node is full and the host busy", d.Event.Kind)
	}
	equal(t, "holders", waitFor(t, waits, id(3), contract.WaitKindCheckCapacity).Holders, []contract.UUID{id(1), id(2)})

	// Re-decided on the next pass: one check on the node ends and the waiting one takes its place.
	delete(s.Runs, id(1))
	d, waits = evaluate(t, s)
	equal(t, "placement after one ended", admittedAt(t, d, waits, 3), contract.Key("mini"))
}

// TestASixTokenCheckLeavesTwoTokensOnTheNode: beside a running 6-token check, a 4-token one does not fit the 8-token
// node, a 2-token one does.
func TestASixTokenCheckLeavesTwoTokensOnTheNode(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.HostBusy = true
	s.Runs[id(3)] = check(3, "running", 6, 7168, "mini")
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("decided %s, want the 4-token check to wait beside the 6-token one", d.Event.Kind)
	}
	waitFor(t, waits, id(1), contract.WaitKindCheckCapacity)

	delete(s.Runs, id(1))
	s.Runs[id(2)] = check(2, "waiting", 2, 4096, "")
	d, waits = evaluate(t, s)
	equal(t, "2-token placement", admittedAt(t, d, waits, 2), contract.Key("mini"))
}

// TestAnUnplaceableNodeIsSkippedUntilItIsPlaceableAgain: the health owner leaving a node out of PlaceableNodes
// sends the check to the host now, or makes it wait while the host is busy and a placeable node could take it, or,
// with no placeable node left, admits it without placement to wait for the host in the broker; once the node is
// placeable again (a good probe) it takes the check.
func TestAnUnplaceableNodeIsSkippedUntilItIsPlaceableAgain(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432), nodeRow("spare", 8, 18432))
	s.PlaceableNodes = []contract.Key{"spare"}
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	d, waits := evaluate(t, s)
	equal(t, "placement past the unhealthy node", admittedAt(t, d, waits, 1), contract.Key("spare"))

	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(3)] = check(3, "running", 6, 4096, "mini")
	d, waits = evaluate(t, s)
	equal(t, "placement past the unhealthy node beside a full one", admittedAt(t, d, waits, 1), contract.Key("host"))

	s.HostBusy = true
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("decided %s, want a wait while the placeable node is full and the host busy", d.Event.Kind)
	}
	waitFor(t, waits, id(1), contract.WaitKindCheckCapacity)

	s.PlaceableNodes = nil
	d, waits = evaluate(t, s)
	equal(t, "placement with no placeable node and a busy host", admittedAt(t, d, waits, 1), contract.Key(""))

	delete(s.Runs, id(3))
	s.PlaceableNodes = []contract.Key{"mini"}
	d, waits = evaluate(t, s)
	equal(t, "placement once cleared", admittedAt(t, d, waits, 1), contract.Key("mini"))
}

// TestZeroNodesLeaveCheckAdmissionUnchanged: without nodes a check is admitted at once with no placement whatever
// the host-busy fact, and a non-check run is never placed even with nodes.
func TestZeroNodesLeaveCheckAdmissionUnchanged(t *testing.T) {
	for _, busy := range []bool{false, true} {
		s := snapshot(t)
		s.HostBusy = busy
		s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
		s.Runs[id(3)] = check(3, "running", 6, 7168, "")
		d, waits := evaluate(t, s)
		equal(t, "placement without nodes", admittedAt(t, d, waits, 1), contract.Key(""))
	}

	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(4)] = run(4, "deliver", "waiting")
	d, waits := evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", id(1004), ptr(id(4)))
	if p := d.Payload.(contract.EventPayloadStageRunAdmitted); p.Placement != nil {
		t.Fatalf("a deliver run admitted with placement %q, want none", *p.Placement)
	}
}

// TestCheckCapacityWaitIsPerCheckAndKeepsHaltFirst: a halt still holds a check back first, and a placed check does not
// keep an execute run from its slot.
func TestCheckCapacityWaitIsPerCheckAndKeepsHaltFirst(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.HostBusy = true
	s.Runs[id(3)] = check(3, "running", 6, 4096, "mini")
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	s.Runs[id(2)] = run(2, "execute", "waiting")
	d, waits := evaluate(t, s)
	waitFor(t, waits, id(1), contract.WaitKindCheckCapacity)
	decision(t, d, waits, "stage_run.admitted", id(1002), ptr(id(2)))

	setSwitch(t, &s, switchSet(1, at(30), "pause", ptr(2), nil))
	_, waits = evaluate(t, s)
	equal(t, "first wait under a halt", waits[id(1)][0].Kind, contract.WaitKindHalted)
}

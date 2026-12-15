package step4_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
)

// Task 17707 (remote check placement), AC-1: with a node configured, a waiting check run is placed on a node when
// it fits; with zero nodes behaviour is unchanged. Task 28726, AC-1/AC-2: when no node fits it now (none placeable,
// none large enough, or every fitting node full), it is admitted at once without placement, so its one host request
// waits in the broker's FIFO queue without bound; a check never waits in faro for check capacity, and nothing about
// the host's load is read. The queue decides placement on every pass, from the snapshot alone:
//   - Snapshot.Config.Nodes are the configured nodes (totals, config order);
//   - Snapshot.PlaceableNodes are the node ids the node health owner reports ok now; a configured node not listed
//     (unhealthy, or never probed) takes no check;
//   - Run.Need is a check run's whole need (its stage's capacity row) and Run.Placement where a non-waiting check
//     runs (a node id, or empty on the host; "host" on a run admitted before task 28726).
// A node's use is the sum of the needs of the non-waiting check runs placed on it. The first node in config order
// that fits the whole need (cpu_tokens and mem_mib) wins; the admitted payload names the placement, which the start
// job carries.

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

// onHost requires the decision to admit run n of its task without placement: the host, its one request waiting in
// the broker without bound; run n waits for nothing in faro.
func onHost(t *testing.T, d *queue.Decision, waits queue.WaitMap, n int) {
	t.Helper()
	equal(t, "placement", admittedAt(t, d, waits, n), contract.Key(""))
	if w := waits[id(n)]; len(w) != 0 {
		t.Fatalf("check %d admitted and waiting %v, want no wait", n, w)
	}
}

// TestCheckPlacementPrefersAFittingNodeElseQueuesOnTheHost is the placement rule as a table over snapshots.
func TestCheckPlacementPrefersAFittingNodeElseQueuesOnTheHost(t *testing.T) {
	const waiting = 1
	for _, tc := range []struct {
		name      string
		nodes     []contract.NodeRow
		placeable []contract.Key
		need      [2]int
		running   []queue.Run
		want      contract.Key // "" is an admission without placement: the host's queue
	}{
		{name: "an idle node that fits", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{6, 7168}, want: "mini"},
		{name: "the first fitting node in config order", nodes: []contract.NodeRow{nodeRow("small", 2, 4096), nodeRow("mini", 8, 18432), nodeRow("big", 16, 65536)},
			placeable: []contract.Key{"big", "mini", "small"}, need: [2]int{4, 4096}, want: "mini"},
		{name: "the host's queue when the fitting node is full", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{4, 4096}, running: []queue.Run{check(3, "running", 6, 4096, "mini")}},
		{name: "the host's queue when the fitting node's memory is full", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{2, 8192}, running: []queue.Run{check(3, "running", 2, 12288, "mini")}},
		{name: "the host's queue when every fitting node is full and checks hold the host too", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)},
			placeable: []contract.Key{"mini"}, need: [2]int{4, 4096},
			running: []queue.Run{check(3, "running", 6, 7168, "mini"), check(4, "starting", 6, 7168, ""), check(5, "running", 6, 7168, "host")}},
		{name: "the host's queue when no node's tokens could ever fit", nodes: []contract.NodeRow{nodeRow("mini", 4, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{6, 4096}},
		{name: "the host's queue when no node's memory could ever fit", nodes: []contract.NodeRow{nodeRow("mini", 8, 4096)}, placeable: []contract.Key{"mini"},
			need: [2]int{4, 7168}},
		{name: "the host's queue when the only node is not placeable", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)},
			need: [2]int{4, 4096}},
		{name: "the host's queue when the placeable node is too small", nodes: []contract.NodeRow{nodeRow("small", 2, 4096), nodeRow("mini", 8, 18432)},
			placeable: []contract.Key{"small"}, need: [2]int{4, 4096}},
		{name: "a node that checks on the host leave free", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{8, 18432}, running: []queue.Run{check(3, "running", 6, 7168, ""), check(4, "running", 6, 7168, "host")}, want: "mini"},
		{name: "the second node when the first is full", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432), nodeRow("spare", 4, 8192)},
			placeable: []contract.Key{"mini", "spare"}, need: [2]int{4, 4096},
			running: []queue.Run{check(3, "running", 6, 4096, "mini")}, want: "spare"},
		{name: "a stopping check still holds its node", nodes: []contract.NodeRow{nodeRow("mini", 8, 18432)}, placeable: []contract.Key{"mini"},
			need: [2]int{4, 4096}, running: []queue.Run{check(3, "stopping", 6, 4096, "mini")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := withNodes(t, tc.nodes...)
			s.PlaceableNodes = tc.placeable
			s.Runs[id(waiting)] = check(waiting, "waiting", tc.need[0], tc.need[1], "")
			for i, r := range tc.running {
				s.Runs[id(3+i)] = r
			}
			d, waits := evaluate(t, s)
			if tc.want == "" {
				onHost(t, d, waits, waiting)
				return
			}
			equal(t, "placement", admittedAt(t, d, waits, waiting), tc.want)
		})
	}
}

// TestChecksBeyondAFullNodeAreAllQueuedOnTheHost: the first two 4-token checks share the 8-token node; every later
// one finds it full and is admitted to the host's queue on its own pass, none waiting in faro; once a check on the
// node ends, the next waiting check takes its place there.
func TestChecksBeyondAFullNodeAreAllQueuedOnTheHost(t *testing.T) {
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
	for n := 3; n <= 6; n++ {
		s.Runs[id(n)] = check(n, "waiting", 4, 4096, "")
	}
	for n := 3; n <= 6; n++ {
		d, waits = evaluate(t, s)
		onHost(t, d, waits, n)
		for later := n + 1; later <= 6; later++ {
			if w := waits[id(later)]; len(w) != 0 {
				t.Fatalf("check %d waits %v while the host takes every check, want no wait", later, w)
			}
		}
		s.Runs[id(n)] = check(n, "starting", 4, 4096, "")
	}

	// A check queued on the host stays there; the next waiting one takes the node a check left.
	delete(s.Runs, id(1))
	s.Runs[id(7)] = check(7, "waiting", 4, 4096, "")
	d, waits = evaluate(t, s)
	equal(t, "placement after one ended", admittedAt(t, d, waits, 7), contract.Key("mini"))
}

// TestASixTokenCheckLeavesTwoTokensOnTheNode: beside a running 6-token check, a 4-token one does not fit the 8-token
// node and goes to the host's queue, a 2-token one does fit.
func TestASixTokenCheckLeavesTwoTokensOnTheNode(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(3)] = check(3, "running", 6, 7168, "mini")
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	d, waits := evaluate(t, s)
	onHost(t, d, waits, 1)

	delete(s.Runs, id(1))
	s.Runs[id(2)] = check(2, "waiting", 2, 4096, "")
	d, waits = evaluate(t, s)
	equal(t, "2-token placement", admittedAt(t, d, waits, 2), contract.Key("mini"))
}

// TestAnUnplaceableNodeIsSkippedUntilItIsPlaceableAgain: the health owner leaving a node out of PlaceableNodes
// sends the check to the next node, else to the host's queue; once the node is placeable again (a good probe) it
// takes the check.
func TestAnUnplaceableNodeIsSkippedUntilItIsPlaceableAgain(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432), nodeRow("spare", 8, 18432))
	s.PlaceableNodes = []contract.Key{"spare"}
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	d, waits := evaluate(t, s)
	equal(t, "placement past the unhealthy node", admittedAt(t, d, waits, 1), contract.Key("spare"))

	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(3)] = check(3, "running", 6, 4096, "mini")
	d, waits = evaluate(t, s)
	onHost(t, d, waits, 1)

	s.PlaceableNodes = nil
	d, waits = evaluate(t, s)
	onHost(t, d, waits, 1)

	delete(s.Runs, id(3))
	s.PlaceableNodes = []contract.Key{"mini"}
	d, waits = evaluate(t, s)
	equal(t, "placement once cleared", admittedAt(t, d, waits, 1), contract.Key("mini"))
}

// TestZeroNodesLeaveCheckAdmissionUnchanged: without nodes a check is admitted at once with no placement beside a
// running one, and a non-check run is never placed even with nodes.
func TestZeroNodesLeaveCheckAdmissionUnchanged(t *testing.T) {
	s := snapshot(t)
	s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
	s.Runs[id(3)] = check(3, "running", 6, 7168, "")
	d, waits := evaluate(t, s)
	onHost(t, d, waits, 1)

	s = withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(4)] = run(4, "deliver", "waiting")
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", id(1004), ptr(id(4)))
	if p := d.Payload.(contract.EventPayloadStageRunAdmitted); p.Placement != nil {
		t.Fatalf("a deliver run admitted with placement %q, want none", *p.Placement)
	}
}

// TestAHaltStillHoldsACheckBackFirst: a halt holds a check back as any run; without it a check beside a full node is
// admitted to the host's queue.
func TestAHaltStillHoldsACheckBackFirst(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(3)] = check(3, "running", 6, 4096, "mini")
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	d, waits := evaluate(t, s)
	onHost(t, d, waits, 1)

	setSwitch(t, &s, switchSet(1, at(30), "pause", ptr(2), nil))
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("decided %s under a halt, want none", d.Event.Kind)
	}
	equal(t, "first wait under a halt", waits[id(1)][0].Kind, contract.WaitKindHalted)
}

// AC-1, AC-2: a 0-token check row uses no node CPU tokens: it fits a node whose CPU tokens are all
// in use, does not block a full-CPU check on the same node, and is still bounded by memory.
func TestZeroCPUTokenCheckUsesNoNodeTokensAndDoesNotBlockTokens(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.Config.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 0, MemMiB: 512}
	s.PlaceableNodes = []contract.Key{"mini"}

	// Fits when all 8 node CPU tokens are held by another check.
	s.Runs[id(3)] = check(3, "running", 8, 4096, "mini")
	s.Runs[id(1)] = check(1, "waiting", 0, 512, "")
	d, waits := evaluate(t, s)
	equal(t, "0-token check on CPU-full node", admittedAt(t, d, waits, 1), contract.Key("mini"))

	// A held 0-token check does not block a full-CPU (8-token) check on the same node.
	s.Runs = map[contract.UUID]queue.Run{
		id(3): check(3, "running", 0, 512, "mini"),
		id(1): check(1, "waiting", 8, 4096, ""),
	}
	d, waits = evaluate(t, s)
	equal(t, "8-token check beside held 0-token check", admittedAt(t, d, waits, 1), contract.Key("mini"))

	// Two waiting checks in one pass: placing the 0-token one charges 0 CPU tokens, leaving room for 8.
	s.Runs = map[contract.UUID]queue.Run{
		id(1): check(1, "waiting", 0, 512, ""),
		id(2): check(2, "waiting", 8, 4096, ""),
	}
	d, waits = evaluate(t, s)
	equal(t, "first (0-token) placement", admittedAt(t, d, waits, 1), contract.Key("mini"))
	if len(waits[id(2)]) != 0 {
		t.Fatalf("second check waits %v beside a 0-token check", waits[id(2)])
	}
	s.Runs[id(1)] = check(1, "starting", 0, 512, "mini")
	d, waits = evaluate(t, s)
	equal(t, "second (8-token) placement", admittedAt(t, d, waits, 2), contract.Key("mini"))

	// Memory still bounds a 0-token check.
	s = withNodes(t, nodeRow("mini", 8, 4096))
	s.Config.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 0, MemMiB: 512}
	s.PlaceableNodes = []contract.Key{"mini"}
	s.Runs[id(3)] = check(3, "running", 0, 4096, "mini")
	s.Runs[id(1)] = check(1, "waiting", 0, 512, "")
	d, waits = evaluate(t, s)
	onHost(t, d, waits, 1)
}

package step4_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
)

// Task 124767, AC-1: the host and every node are equal candidates for a check. Each pass places every waiting check,
// from the snapshot alone, on the first executor in preference order with room for its whole need; with none it stays
// waiting in faro, holding nothing, and is placed again on the next pass:
//   - Config.Nodes are the configured nodes (totals, config order) and PlaceableNodes the ids their health owner
//     reports ok now; a node's room is its totals less the needs of the non-waiting check runs placed on it;
//   - HostRoom is what a request for the host's capacity made now would find free, nil while nobody knows;
//   - Config.CheckExecutors is the preference order; absent, the nodes in config order and then the host.
// The admitted payload always names the placement, "host" or a node id, with or without nodes.

const onHost contract.Key = "host"

// nodeRow is a configured node row.
func nodeRow(id contract.Key, cpuTokens, memMiB int) contract.NodeRow {
	return contract.NodeRow{ID: id, Ssh: id + "-alias", CPUTokens: cpuTokens, MemMiB: memMiB}
}

// withNodes is snapshot with the given nodes, all placeable, and the remote-check capacity row nodes need.
func withNodes(t *testing.T, nodes ...contract.NodeRow) queue.Snapshot {
	t.Helper()
	s := snapshot(t)
	s.Config.Nodes = nodes
	s.Config.Capacity = contract.ConfigCapacity{}
	for k, v := range example[contract.Config](t, "config.example").Capacity {
		s.Config.Capacity[k] = v
	}
	s.Config.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
	for _, n := range nodes {
		s.PlaceableNodes = append(s.PlaceableNodes, n.ID)
	}
	return s
}

// check is check run n needing cpuTokens and memMiB, in state; a non-waiting one runs at placement, its capacity held.
func check(n int, state contract.ActiveStageRunState, cpuTokens, memMiB int, placement contract.Key) queue.Run {
	r := run(n, "check", state)
	r.Need = queue.Need{CPUTokens: cpuTokens, MemMiB: memMiB}
	r.Placement = placement
	if state != "waiting" {
		r.Capacity = ptr(contract.BrokerStatusHeld)
	}
	return r
}

// admittedAt requires the decision to admit check run n of its task, waiting for nothing, and returns its placement.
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
	if p.Placement == nil || *p.Placement == "" {
		t.Fatalf("a check admission names placement %v, want the executor it was placed on", p.Placement)
	}
	if w := waits[id(n)]; len(w) != 0 {
		t.Fatalf("check %d admitted and waiting %v, want no wait", n, w)
	}
	return *p.Placement
}

// waitsInFaro requires no decision and check run n to wait for kind alone, naming holders.
func waitsInFaro(t *testing.T, d *queue.Decision, waits queue.WaitMap, n int, kind contract.WaitKind, holders ...int) {
	t.Helper()
	if d != nil {
		t.Fatalf("decided %s for run %v, want check %d left waiting", d.Event.Kind, d.Event.StageRunID, n)
	}
	want := []contract.UUID{}
	for _, h := range holders {
		want = append(want, id(h))
	}
	equal(t, "waits", encoded(t, waits[id(n)]), encoded(t, []contract.Wait{{Kind: kind, Holders: want}}))
}

// TestACheckStartsOnTheFirstExecutorWithRoom is the placement rule as a table over snapshots.
func TestACheckStartsOnTheFirstExecutorWithRoom(t *testing.T) {
	mini, spare, small := nodeRow("mini", 8, 18432), nodeRow("spare", 8, 18432), nodeRow("small", 2, 4096)
	full, none := room(12, 32768), room(0, 0)
	for _, tc := range []struct {
		name    string
		nodes   []contract.NodeRow
		down    contract.Key // the one configured node its health owner leaves out
		order   []contract.Key
		host    *contract.CapacityRow
		need    [2]int
		running []queue.Run
		want    contract.Key // the placement, or "" for a check that stays waiting
		wait    contract.WaitKind
		holders []int
	}{
		{name: "both free, no order configured: the node, so agents keep the host",
			nodes: []contract.NodeRow{mini}, host: full, need: [2]int{6, 7168}, want: "mini"},
		{name: "both free, the host preferred", nodes: []contract.NodeRow{mini}, order: []contract.Key{"host", "mini"},
			host: full, need: [2]int{6, 7168}, want: onHost},
		{name: "a node preferred against config order", nodes: []contract.NodeRow{mini, spare}, order: []contract.Key{"spare", "host", "mini"},
			host: full, need: [2]int{6, 7168}, want: "spare"},
		{name: "the preferred node full, the host next in order before a free node", nodes: []contract.NodeRow{mini, spare},
			order: []contract.Key{"spare", "host", "mini"}, host: full, need: [2]int{6, 7168},
			running: []queue.Run{check(3, "running", 6, 7168, "spare")}, want: onHost},
		{name: "the first fitting node in config order", nodes: []contract.NodeRow{small, mini, spare}, host: full,
			need: [2]int{4, 4096}, want: "mini"},
		{name: "the second node when the first is full", nodes: []contract.NodeRow{mini, spare}, host: none, need: [2]int{4, 4096},
			running: []queue.Run{check(3, "running", 6, 4096, "mini")}, want: "spare"},
		{name: "the host when the node is full", nodes: []contract.NodeRow{mini}, host: full, need: [2]int{6, 7168},
			running: []queue.Run{check(3, "running", 6, 7168, "mini")}, want: onHost},
		{name: "the host when the node's memory is full", nodes: []contract.NodeRow{mini}, host: full, need: [2]int{2, 8192},
			running: []queue.Run{check(3, "running", 2, 12288, "mini")}, want: onHost},
		{name: "the host while a stopping check still holds the node", nodes: []contract.NodeRow{mini}, host: full, need: [2]int{4, 4096},
			running: []queue.Run{check(3, "stopping", 6, 4096, "mini")}, want: onHost},
		{name: "the host when the node is unhealthy", nodes: []contract.NodeRow{mini}, down: "mini", host: full, need: [2]int{4, 4096}, want: onHost},
		{name: "the host when the node is too small", nodes: []contract.NodeRow{small}, host: full, need: [2]int{4, 4096}, want: onHost},
		{name: "the host with exactly the room it needs", nodes: []contract.NodeRow{small}, host: room(6, 7168), need: [2]int{6, 7168}, want: onHost},
		{name: "the host's room already leaves out the check it runs", host: room(6, 7168), need: [2]int{6, 7168},
			running: []queue.Run{check(3, "running", 6, 7168, onHost)}, want: onHost},
		{name: "the node when the preferred host has no room", nodes: []contract.NodeRow{mini}, order: []contract.Key{"host", "mini"},
			host: room(5, 32768), need: [2]int{6, 7168}, want: "mini"},
		{name: "the node beside checks on the host", nodes: []contract.NodeRow{mini}, host: none, need: [2]int{8, 18432},
			running: []queue.Run{check(3, "running", 6, 7168, onHost)}, want: "mini"},
		{name: "the node while the host's room is unknown", nodes: []contract.NodeRow{mini}, need: [2]int{6, 7168}, want: "mini"},
		{name: "the host without nodes", host: full, need: [2]int{6, 7168}, want: onHost},

		{name: "nowhere: the node is full and the host short of tokens", nodes: []contract.NodeRow{mini}, host: room(5, 32768), need: [2]int{6, 7168},
			running: []queue.Run{check(3, "running", 6, 7168, "mini")}, wait: contract.WaitKindCheckCapacity, holders: []int{3}},
		{name: "nowhere: the node is full and the host short of memory", nodes: []contract.NodeRow{mini}, host: room(12, 7167), need: [2]int{6, 7168},
			running: []queue.Run{check(3, "stopping", 6, 7168, "mini"), check(4, "running", 6, 7168, onHost)},
			wait:    contract.WaitKindCheckCapacity, holders: []int{3, 4}},
		{name: "nowhere without nodes: the host is full of agents", host: none, need: [2]int{6, 7168}, wait: contract.WaitKindCheckCapacity},
		{name: "nowhere: larger than every executor", nodes: []contract.NodeRow{mini, small}, host: full, need: [2]int{16, 7168},
			wait: contract.WaitKindCheckCapacity},
		{name: "nowhere: the node is full and nobody knows the host's room", nodes: []contract.NodeRow{mini}, need: [2]int{6, 7168},
			running: []queue.Run{check(3, "running", 6, 7168, "mini")}, wait: contract.WaitKindBrokerUnavailable},
		{name: "nowhere without nodes: nobody knows the host's room", need: [2]int{6, 7168}, wait: contract.WaitKindBrokerUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t)
			if len(tc.nodes) > 0 {
				s = withNodes(t, tc.nodes...)
			}
			if tc.down != "" {
				s.PlaceableNodes = nil
			}
			s.Config.CheckExecutors, s.HostRoom = tc.order, tc.host
			s.Runs[id(1)] = check(1, "waiting", tc.need[0], tc.need[1], "")
			for i, r := range tc.running {
				s.Runs[id(3+i)] = r
			}
			d, waits := evaluate(t, s)
			if tc.want == "" {
				waitsInFaro(t, d, waits, 1, tc.wait, tc.holders...)
				return
			}
			equal(t, "placement", admittedAt(t, d, waits, 1), tc.want)
		})
	}
}

// TestAWaitingCheckTakesWhicheverExecutorFreesFirst: placement is not decided once. The same waiting check is placed
// again on every pass and goes to the executor that frees first, the node or the host.
func TestAWaitingCheckTakesWhicheverExecutorFreesFirst(t *testing.T) {
	waiting := func() queue.Snapshot {
		s := withNodes(t, nodeRow("mini", 8, 18432))
		s.HostRoom = room(5, 32768)
		s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
		s.Runs[id(3)] = check(3, "running", 6, 7168, "mini")
		for range 3 {
			d, waits := evaluate(t, s)
			waitsInFaro(t, d, waits, 1, contract.WaitKindCheckCapacity, 3)
		}
		return s
	}
	for _, tc := range []struct {
		name  string
		frees func(s *queue.Snapshot)
		want  contract.Key
	}{
		{"the node's check ends", func(s *queue.Snapshot) { delete(s.Runs, id(3)) }, "mini"},
		{"an agent on the host ends", func(s *queue.Snapshot) { s.HostRoom = room(6, 32768) }, onHost},
		{"a second node becomes healthy", func(s *queue.Snapshot) {
			s.Config.Nodes = append(s.Config.Nodes, nodeRow("spare", 8, 18432))
			s.PlaceableNodes = append(s.PlaceableNodes, "spare")
		}, "spare"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := waiting()
			tc.frees(&s)
			d, waits := evaluate(t, s)
			equal(t, "placement", admittedAt(t, d, waits, 1), tc.want)
		})
	}
}

// TestAWaitingCheckHoldsBackNoOtherRun: a check with no room reserves nothing, so later work in the queue starts past
// it: an agent run, a delivery, and a smaller check that fits where the larger one does not.
func TestAWaitingCheckHoldsBackNoOtherRun(t *testing.T) {
	full := func() queue.Snapshot {
		s := withNodes(t, nodeRow("mini", 8, 18432))
		s.HostRoom = room(5, 32768)
		s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
		s.Runs[id(3)] = check(3, "running", 6, 7168, "mini")
		return s
	}
	s := full()
	s.Runs[id(5)] = run(5, "execute", "waiting")
	d, waits := evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", id(1005), ptr(id(5)))
	equal(t, "the check's wait", waitFor(t, waits, id(1), contract.WaitKindCheckCapacity).Holders, []contract.UUID{id(3)})

	s = full()
	s.Runs[id(5)] = run(5, "deliver", "waiting")
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", id(1005), ptr(id(5)))
	if p := d.Payload.(contract.EventPayloadStageRunAdmitted); p.Placement != nil {
		t.Fatalf("a deliver run admitted with placement %q, want none", *p.Placement)
	}

	s = full()
	s.Runs[id(5)] = check(5, "waiting", 2, 4096, "")
	d, waits = evaluate(t, s)
	equal(t, "the 2-token check's placement", admittedAt(t, d, waits, 5), contract.Key("mini"))
	waitFor(t, waits, id(1), contract.WaitKindCheckCapacity)
}

// TestWaitingChecksAreServedInQueueOrder: of two checks that fit the same free executor the older is placed.
func TestWaitingChecksAreServedInQueueOrder(t *testing.T) {
	s := snapshot(t)
	s.HostRoom = room(6, 7168)
	s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
	s.Runs[id(2)] = check(2, "waiting", 6, 7168, "")
	d, waits := evaluate(t, s)
	equal(t, "placement", admittedAt(t, d, waits, 1), onHost)
}

// TestTheHostTakesOneUnansweredCheckAtATime: the host's room cannot show a check it was just given until the broker
// has answered for it, so meanwhile the host takes no other one; a node, whose use faro counts itself, still does.
func TestTheHostTakesOneUnansweredCheckAtATime(t *testing.T) {
	for _, placement := range []contract.Key{onHost, ""} { // "" is a check admitted before every admission named its placement
		s := snapshot(t)
		s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
		unanswered := check(3, "starting", 6, 7168, placement)
		unanswered.Capacity = nil
		s.Runs[id(3)] = unanswered
		d, waits := evaluate(t, s)
		waitsInFaro(t, d, waits, 1, contract.WaitKindCheckCapacity, 3)

		s.Runs[id(3)] = check(3, "starting", 6, 7168, placement)
		d, waits = evaluate(t, s)
		equal(t, "placement once the broker answered", admittedAt(t, d, waits, 1), onHost)
	}

	s := withNodes(t, nodeRow("mini", 16, 32768))
	s.Runs[id(1)] = check(1, "waiting", 6, 7168, "")
	unanswered := check(3, "starting", 6, 7168, "mini")
	unanswered.Capacity = nil
	s.Runs[id(3)] = unanswered
	d, waits := evaluate(t, s)
	equal(t, "placement beside an unanswered check on the node", admittedAt(t, d, waits, 1), contract.Key("mini"))
	s.Config.CheckExecutors = []contract.Key{onHost, "mini"}
	d, waits = evaluate(t, s)
	equal(t, "host placement beside an unanswered check on the node", admittedAt(t, d, waits, 1), onHost)
}

// TestANodesSlotsFollowItsTokens: two 4-token checks share the 8-token node, in one pass or two, and a third waits
// until one of them ends.
func TestANodesSlotsFollowItsTokens(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.HostRoom = room(0, 0)
	for n := 1; n <= 3; n++ {
		s.Runs[id(n)] = check(n, "waiting", 4, 4096, "")
	}
	d, waits := evaluate(t, s)
	equal(t, "first placement", admittedAt(t, d, waits, 1), contract.Key("mini"))
	if len(waits[id(2)]) != 0 {
		t.Fatalf("second check waits %v in the pass that places the first; the node still fits it", waits[id(2)])
	}
	waitFor(t, waits, id(3), contract.WaitKindCheckCapacity)

	s.Runs[id(1)] = check(1, "starting", 4, 4096, "mini")
	d, waits = evaluate(t, s)
	equal(t, "second placement", admittedAt(t, d, waits, 2), contract.Key("mini"))

	s.Runs[id(2)] = check(2, "running", 4, 4096, "mini")
	d, waits = evaluate(t, s)
	waitsInFaro(t, d, waits, 3, contract.WaitKindCheckCapacity, 1, 2)

	delete(s.Runs, id(1))
	d, waits = evaluate(t, s)
	equal(t, "placement after one ended", admittedAt(t, d, waits, 3), contract.Key("mini"))
}

// TestAHaltStillHoldsACheckBackFirst: a halt holds a check back as any run, whatever room there is.
func TestAHaltStillHoldsACheckBackFirst(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.Runs[id(1)] = check(1, "waiting", 4, 4096, "")
	setSwitch(t, &s, switchSet(1, at(30), "pause", ptr(2), nil))
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("decided %s under a halt, want none", d.Event.Kind)
	}
	equal(t, "first wait under a halt", waits[id(1)][0].Kind, contract.WaitKindHalted)
}

// A 0-token check takes no CPU tokens of any executor: it fits a node or a host whose tokens are all in use, blocks no
// full-CPU check on the same node, and is still bounded by memory.
func TestZeroCPUTokenCheckUsesNoTokensAndDoesNotBlockTokens(t *testing.T) {
	s := withNodes(t, nodeRow("mini", 8, 18432))
	s.HostRoom = room(0, 512)

	s.Runs[id(3)] = check(3, "running", 8, 4096, "mini")
	s.Runs[id(1)] = check(1, "waiting", 0, 512, "")
	d, waits := evaluate(t, s)
	equal(t, "0-token check on a CPU-full node", admittedAt(t, d, waits, 1), contract.Key("mini"))
	s.PlaceableNodes = nil
	d, waits = evaluate(t, s)
	equal(t, "0-token check on a CPU-full host", admittedAt(t, d, waits, 1), onHost)
	s.PlaceableNodes = []contract.Key{"mini"}

	s.Runs = map[contract.UUID]queue.Run{
		id(3): check(3, "running", 0, 512, "mini"),
		id(1): check(1, "waiting", 8, 4096, ""),
	}
	d, waits = evaluate(t, s)
	equal(t, "8-token check beside a held 0-token check", admittedAt(t, d, waits, 1), contract.Key("mini"))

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

	s = withNodes(t, nodeRow("mini", 8, 4096))
	s.HostRoom = room(8, 511)
	s.Runs[id(3)] = check(3, "running", 0, 4096, "mini")
	s.Runs[id(1)] = check(1, "waiting", 0, 512, "")
	d, waits = evaluate(t, s)
	waitsInFaro(t, d, waits, 1, contract.WaitKindCheckCapacity, 3)
}

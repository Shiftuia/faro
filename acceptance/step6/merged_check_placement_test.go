package step6_test

// Task 48775 AC-2: the merged check that must run (main moved since the task's check passed) is placed by the same
// rule as the check stage, through the writer on the shipped dev.repo v14 and the busy-host rig of
// busy_host_check_test.go: the first node that fits takes it, else its one host request waits FIFO in the broker. The
// integrate runs around it hold only the light capacity on the host, never a node and never the check's share.

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// unchecked is integrate's result when main moved to main since the check: the change squashed onto it is the merged
// commit merged, recorded as the run's output for the merged check.
func unchecked(task contract.UUID, main, merged string) func(contract.UUID) object {
	return func(run contract.UUID) object {
		out := outputOf(run, main, merged)
		return object{"schema": "faro/result.integrate.v5", "routing_key": "unchecked", "body": object{
			"status": "unchecked", "main": main, "commit": merged, "tip": merged, "attempts": 1,
			"paths": []object{}, "checked_by": nil,
			"members": []object{{
				"stage_run_id": string(run), "task_id": string(task), "task_seq": 1, "status": "unchecked",
				"commit": merged, "paths": []object{}, "out_ref": out["ref"], "checked_by": nil,
			}},
		}, "output": out, "tree_sha": nil}
	}
}

// lightIntegrate requires integrate run p of the rig to hold the light capacity on the host: no placement, and its
// one broker request for the light row.
func (r *hostRig) lightIntegrate(p pendingRun) {
	r.t.Helper()
	want(r.t, string(r.jobCapacity(p.run).Key), "light")
	want(r.t, r.placement(p.run), "")
	if req, ok := r.b.Requests[p.run]; !ok || req.Capacity.Key != "light" {
		r.t.Fatalf("integrate run %s asked the broker %+v (asked %v), want the light capacity: integrate runs no check", p.run, req, ok)
	}
}

// toMergedCheck drives task from its check (passed on commit, wherever it was placed) through an approved review, a
// delivery and an integrate run that ends unchecked on a moved main, makes the host busy when busy is set, and claims
// the merged check that follows. It returns that integrate run, the merged commit and the merged check run.
func (r *hostRig) toMergedCheck(task contract.UUID, commit string, busy bool) (integ pendingRun, merged string, check pendingRun) {
	r.t.Helper()
	first := r.toCheck(task, commit)
	r.passed(task, first, commit)
	review := r.start(task, "review")
	r.end(task, review, reviewDoneAs("faro/result.review.v3", "approve", nil)(review.run))
	deliver := r.start(task, "deliver")
	r.end(task, deliver, delivered(commit)(deliver.run))
	integ = r.start(task, "integrate")
	r.lightIntegrate(integ)
	merged = commitOf("merged-" + commit)
	r.end(task, integ, unchecked(task, commitOf("moved-main"), merged)(integ.run))
	want(r.t, r.runOf(integ.run), "succeeded/-/-")
	r.b.busy = busy
	return integ, merged, r.start(task, "merged_check")
}

// A node that fits takes the merged check, as it takes a check: its start job is placed there and its capacity held,
// while the integrate run before it held only the light share on the host; the merged check passes and the integrate
// run after it is light again.
func TestAMergedCheckIsPlacedOnTheFirstNodeThatFits(t *testing.T) {
	r := newHostRig(t, contractNode())
	must(t, r.e.ProbeNodes(t.Context()))
	task := r.submit("merged-check-on-node")
	_, merged, check := r.toMergedCheck(task, commitOf("impl-merged-node"), false)
	want(t, string(r.jobCapacity(check.run).Key), "check")
	want(t, r.placement(check.run), "mini")
	want(t, capacity(t, r.f, check.run), "held")

	r.end(task, check, checkDone(t, "passed", merged)(check.run))
	want(t, r.runOf(check.run), "succeeded/-/-")
	again := r.start(task, "integrate")
	r.lightIntegrate(again)
	r.noLossNoGate(task)
}

// With no node that can take it, the merged check waits in the host queue on its one run, like a check (task 28726):
// no placement, starting with its capacity waiting however many passes run, one request, granted in its turn.
func TestAMergedCheckNoNodeFitsWaitsInTheHostQueueOnOneRun(t *testing.T) {
	r := newHostRig(t)
	task := r.submit("merged-check-busy-host")
	_, merged, check := r.toMergedCheck(task, commitOf("impl-merged-host"), true)
	want(t, r.placement(check.run), "")
	want(t, r.runOf(check.run), "starting/-/-")
	want(t, capacity(t, r.f, check.run), "waiting")
	for range 10 {
		r.tick()
	}
	want(t, r.runOf(check.run), "starting/-/-")
	want(t, capacity(t, r.f, check.run), "waiting")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='merged_check'", task), 1)
	want(t, len(r.b.queue), 1)

	r.b.free(t)
	must(t, r.e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, r.f, check.run), "held")
	r.end(task, check, checkDone(t, "passed", merged)(check.run))
	want(t, r.runOf(check.run), "succeeded/-/-")
	r.noLossNoGate(task)
}

// contractNode is the rig's one node, large enough for a 6-token check.
func contractNode() contract.NodeRow {
	return contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}
}

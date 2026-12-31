package step6_test

// Task 48775 AC-2, task 124767 AC-1: the merged check that must run (main moved since the task's check passed) is placed
// by the same rule as the check stage, through the writer on the shipped dev.repo and the rig of
// busy_host_check_test.go: the first executor with room takes it, else it waits in faro and asks for nothing. The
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
// delivery and an integrate run that ends unchecked on a moved main; the merged check on the merged commit it returns
// is then derived.
func (r *hostRig) toMergedCheck(task contract.UUID, commit string) (merged string) {
	r.t.Helper()
	first := r.toCheck(task, commit)
	r.passed(task, first, commit)
	review := r.start(task, "review")
	r.end(task, review, reviewDoneAs("faro/result.review.v3", "approve", nil)(review.run))
	deliver := r.start(task, "deliver")
	r.end(task, deliver, delivered(commit)(deliver.run))
	integ := r.start(task, "integrate")
	r.lightIntegrate(integ)
	merged = commitOf("merged-" + commit)
	r.end(task, integ, unchecked(task, commitOf("moved-main"), merged)(integ.run))
	want(r.t, r.runOf(integ.run), "succeeded/-/-")
	must(r.t, r.e.ReconcileCapacity(r.t.Context()))
	return merged
}

// A node that fits takes the merged check, as it takes a check: its start job is placed there and its capacity held,
// while the integrate run before it held only the light share on the host; the merged check passes and the integrate
// run after it is light again.
func TestAMergedCheckIsPlacedOnTheFirstNodeThatFits(t *testing.T) {
	r := newHostRig(t, contractNode())
	must(t, r.e.ProbeNodes(t.Context()))
	task := r.submit("merged-check-on-node")
	merged := r.toMergedCheck(task, commitOf("impl-merged-node"))
	check := r.start(task, "merged_check")
	want(t, string(r.jobCapacity(check.run).Key), "check")
	want(t, r.placement(check.run), "mini")
	want(t, capacity(t, r.f, check.run), "held")

	r.end(task, check, checkDone(t, "passed", merged)(check.run))
	want(t, r.runOf(check.run), "succeeded/-/-")
	again := r.start(task, "integrate")
	r.lightIntegrate(again)
	r.noLossNoGate(task)
}

// With no executor that has room, the merged check waits in faro on its one run, like a check, and starts on the host
// once that has room.
func TestAMergedCheckNoExecutorHasRoomForWaitsInFaro(t *testing.T) {
	r := newHostRig(t)
	task := r.submit("merged-check-busy-host")
	merged := r.toMergedCheck(task, commitOf("impl-merged-host"))
	r.b.setFree(5, 1<<20)
	for range 5 {
		r.tick()
	}
	run := r.waitsInFaro(task, "merged_check", "check_capacity")

	r.b.setFree(6, 7168)
	check := r.start(task, "merged_check")
	want(t, check.run, run)
	want(t, r.placement(run), "host")
	want(t, r.grantWait(run), "0")
	want(t, capacity(t, r.f, run), "held")
	r.end(task, check, checkDone(t, "passed", merged)(run))
	want(t, r.runOf(run), "succeeded/-/-")
	r.noLossNoGate(task)
}

// contractNode is the rig's one node, large enough for a 6-token check.
func contractNode() contract.NodeRow {
	return contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}
}

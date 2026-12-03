package step4_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A repo lease is a declared need of any stage kind: an agent run whose stage leases its task's primary repo waits
// on repo_lease behind the run holding that repo, and is admitted with both its route and the lease once the
// holder leaves the active set.
func TestFR25ExecuteStageWaitsForItsDeclaredLease(t *testing.T) {
	s := snapshot(t)
	holder := run(3, "deliver", "running")
	holder.RepoID = "hostres"
	waiter := run(4, "execute", "waiting")
	waiter.RepoID = "hostres"
	s.Runs[id(3)], s.Runs[id(4)] = holder, waiter

	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("an agent run was admitted beside the holder of its repo: %+v", d)
	}
	equal(t, "holders", waitFor(t, waits, id(4), "repo_lease").Holders, []contract.UUID{id(3)})

	delete(s.Runs, id(3)) // A terminal run leaves the active snapshot, and with it the lease.
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", waiter.Task.ID, ptr(id(4)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if p.Route == nil {
		t.Fatal("the leasing agent run was admitted without a route")
	}
	if p.RepoLease == nil || p.RepoLease.RepoID != "hostres" {
		t.Fatalf("admitted lease %+v, want hostres", p.RepoLease)
	}
}

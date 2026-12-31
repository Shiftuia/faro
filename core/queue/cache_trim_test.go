package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// waitingCheckSnapshot is one waiting check run, ready to admit, under cacheTrimActive.
func waitingCheckSnapshot(cacheTrimActive bool) Snapshot {
	runID := contract.UUID("0193a1b2-0000-7000-8000-000000000050")
	task := Task{
		ID: "0193a1b2-0000-7000-8000-000000000051", EnqueueSeq: 1,
		EnqueuedAt: "2026-11-26T00:00:00Z", PriorityClass: contract.PriorityClassP2,
		WorkType: "research", Stage: "check", Role: "dev", Tier: contract.TierM,
	}
	return Snapshot{
		Now: "2026-11-26T00:01:00Z", Config: baseConfig(), Roles: baseRoles(), HostRoom: &contract.CapacityRow{},
		Runs: map[contract.UUID]Run{
			runID: {
				Task: task, Kind: contract.StageKindCheck, State: contract.ActiveStageRunStateWaiting,
				CreatedSeq: 1, CreatedAt: "2026-11-26T00:00:00Z",
			},
		},
		CacheTrimActive: cacheTrimActive,
	}
}

// TestCacheTrimActiveDefersCheckAdmission pins AC-1's no-admission-while-trimming: GC's exclusive
// window (run-isolation: "GC bounds the module caches") is Evaluate declining to admit a waiting
// check run while CacheTrimActive holds, and admitting it at once once it does not.
func TestCacheTrimActiveDefersCheckAdmission(t *testing.T) {
	d, _, err := Evaluate(waitingCheckSnapshot(true))
	if err != nil {
		t.Fatal(err)
	}
	if d != nil {
		t.Fatalf("admitted %+v while the cache trim window was open, want none", d)
	}

	d, _, err = Evaluate(waitingCheckSnapshot(false))
	if err != nil {
		t.Fatal(err)
	}
	if d == nil || d.Event.Kind != contract.EventKindStageRunAdmitted {
		t.Fatalf("got decision %+v, want the check run admitted once the window was closed", d)
	}
}

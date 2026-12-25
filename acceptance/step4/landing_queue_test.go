package step4_test

// Per-repo landing queue scheduling through pure core/queue (AC-1, AC-2):
//   - An idle repo admits the oldest waiting integrate run as carrier with stage_run.admitted.batch holding up to
//     [[repos]].landing_batch_max runs (default 5); remaining ready runs wait with kind landing and 1-based position.
//   - Order is created_seq, not task priority class.
//   - While a repo lease is held by another stage (deliver), ready integrate runs wait and join the batch together once
//     the lease frees; while a landing run is active on a repo, waiting integrate runs wait landing (position N) while
//     another repo's landing queue proceeds independently.

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
)

func integrateRun(n int, repo contract.Key, state contract.ActiveStageRunState, priority contract.PriorityClass, createdSeq int) queue.Run {
	r := run(n, contract.StageKindIntegrate, state)
	r.RepoID = repo
	r.Task.PriorityClass = priority
	r.CreatedSeq = contract.Seq(createdSeq)
	return r
}

// AC-1: when a repo's landing runner is idle, Evaluate admits the carrier with up to landing_batch_max ready runs
// (default 5 when unset, or the configured cap) and reports 1-based landing positions for the rest.
func TestLandingBatchFormsAtConfigCapDefaultAndCustom(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cap     int
		wantCap int
	}{
		{"default cap 5", 0, 5},
		{"configured cap 2", 2, 2},
		{"configured cap 3", 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t)
			s.Config.Repos[0].LandingBatchMax = tc.cap
			repo := s.Config.Repos[0].ID
			for i := 1; i <= 7; i++ {
				s.Runs[id(i)] = integrateRun(i, repo, contract.ActiveStageRunStateWaiting, "p2", 2000+i)
			}
			d, waits := evaluate(t, s)
			carrier := s.Runs[id(1)]
			decision(t, d, waits, contract.EventKindStageRunAdmitted, carrier.Task.ID, ptr(id(1)))
			p := d.Payload.(contract.EventPayloadStageRunAdmitted)
			if p.RepoLease == nil || p.RepoLease.RepoID != repo {
				t.Fatalf("carrier admission repo_lease = %+v, want %s", p.RepoLease, repo)
			}
			if p.Batch == nil {
				t.Fatalf("carrier admission batch = nil, want %d runs", tc.wantCap)
			}
			equal(t, "batch id", p.Batch.ID, carrier.Task.ID)
			wantRuns := make([]contract.UUID, tc.wantCap)
			for i := range tc.wantCap {
				wantRuns[i] = id(i + 1)
			}
			if !slices.Equal(p.Batch.Runs, wantRuns) {
				t.Fatalf("batch runs = %v, want %v", p.Batch.Runs, wantRuns)
			}
			// Tasks past the cap wait with kind landing and 1-based positions.
			for i := tc.wantCap + 1; i <= 7; i++ {
				w := waitFor(t, waits, id(i), contract.WaitKindLanding)
				equal(t, "queued position", w.Position, ptr(i-tc.wantCap))
				if len(w.Holders) != 0 {
					t.Fatalf("queued run %d landing wait holders = %v, want empty", i, w.Holders)
				}
			}
		})
	}
}

// AC-1: the landing queue orders by readiness (created_seq), never by task priority class.
func TestLandingQueueOrdersByCreatedSeqNotPriority(t *testing.T) {
	s := snapshot(t)
	s.Config.Repos[0].LandingBatchMax = 2
	repo := s.Config.Repos[0].ID
	// p3 arrived first (2001), p1 second (2002), p2 third (2003).
	s.Runs[id(1)] = integrateRun(1, repo, contract.ActiveStageRunStateWaiting, "p3", 2001)
	s.Runs[id(2)] = integrateRun(2, repo, contract.ActiveStageRunStateWaiting, "p1", 2002)
	s.Runs[id(3)] = integrateRun(3, repo, contract.ActiveStageRunStateWaiting, "p2", 2003)

	d, waits := evaluate(t, s)
	decision(t, d, waits, contract.EventKindStageRunAdmitted, s.Runs[id(1)].Task.ID, ptr(id(1)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if p.Batch == nil || p.Batch.ID != s.Runs[id(1)].Task.ID || !slices.Equal(p.Batch.Runs, []contract.UUID{id(1), id(2)}) {
		t.Fatalf("batch = %+v, want [p3(2001), p1(2002)] in created_seq order", p.Batch)
	}
	w := waitFor(t, waits, id(3), contract.WaitKindLanding)
	equal(t, "third run position", w.Position, ptr(1))
}

// AC-1: while another stage holds the repo lease, ready integrate runs wait without admitting; once the lease frees,
// every ready run up to the cap joins the batch together.
func TestLandingBatchWaitsForRepoLeaseAndFormsWholeBatchOnceFree(t *testing.T) {
	s := snapshot(t)
	repo := s.Config.Repos[0].ID
	deliver := run(9, contract.StageKindDeliver, contract.ActiveStageRunStateRunning)
	deliver.RepoID = repo
	s.Runs[id(9)] = deliver
	s.Runs[id(1)] = integrateRun(1, repo, contract.ActiveStageRunStateWaiting, "p2", 2001)
	s.Runs[id(2)] = integrateRun(2, repo, contract.ActiveStageRunStateWaiting, "p2", 2002)

	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("admitted integrate while deliver holds repo lease: %+v", d)
	}
	equal(t, "carrier waits for repo_lease", waitFor(t, waits, id(1), contract.WaitKindRepoLease).Holders, []contract.UUID{id(9)})

	// A third task arrives before the lease frees; once deliver ends, all three form one batch.
	delete(s.Runs, id(9))
	s.Runs[id(3)] = integrateRun(3, repo, contract.ActiveStageRunStateWaiting, "p2", 2003)
	d, waits = evaluate(t, s)
	decision(t, d, waits, contract.EventKindStageRunAdmitted, s.Runs[id(1)].Task.ID, ptr(id(1)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if p.Batch == nil || !slices.Equal(p.Batch.Runs, []contract.UUID{id(1), id(2), id(3)}) {
		t.Fatalf("batch = %+v, want all three waiting runs", p.Batch)
	}
}

// AC-1, AC-2: while one repo has an active landing run, waiting integrate runs on that repo wait with landing
// positions while a second repo's idle landing queue admits its own batch independently.
func TestLandingQueuesAreIndependentPerRepo(t *testing.T) {
	s := snapshot(t)
	repoA := s.Config.Repos[0].ID
	repoB := contract.Key("other-repo")
	other := s.Config.Repos[0]
	other.ID = repoB
	other.Path = "/home/shiftuia/faro-repos/other-repo"
	s.Config.Repos = append(s.Config.Repos, other)

	s.Runs[id(1)] = integrateRun(1, repoA, contract.ActiveStageRunStateRunning, "p2", 2001)
	s.Runs[id(2)] = integrateRun(2, repoA, contract.ActiveStageRunStateWaiting, "p2", 2002)
	s.Runs[id(3)] = integrateRun(3, repoA, contract.ActiveStageRunStateWaiting, "p2", 2003)
	s.Runs[id(4)] = integrateRun(4, repoB, contract.ActiveStageRunStateWaiting, "p2", 2004)
	s.Runs[id(5)] = integrateRun(5, repoB, contract.ActiveStageRunStateWaiting, "p2", 2005)

	d, waits := evaluate(t, s)
	decision(t, d, waits, contract.EventKindStageRunAdmitted, s.Runs[id(4)].Task.ID, ptr(id(4)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if p.Batch == nil || !slices.Equal(p.Batch.Runs, []contract.UUID{id(4), id(5)}) {
		t.Fatalf("repoB batch = %+v, want [4, 5]", p.Batch)
	}
	equal(t, "repoA first queued position", waitFor(t, waits, id(2), contract.WaitKindLanding).Position, ptr(1))
	equal(t, "repoA second queued position", waitFor(t, waits, id(3), contract.WaitKindLanding).Position, ptr(2))
}

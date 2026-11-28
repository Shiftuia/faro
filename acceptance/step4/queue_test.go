package step4_test

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
)

// AC-1 / FR-22 / FR-26. A waiting retry and a queued task share one ranking.
func TestFR22PriorityFIFOAndAging(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		taskClass, runClass  contract.PriorityClass
		taskSeq, runSeq, now int
		wantClaim            bool
	}{
		{"priority before seq", "p1", "p2", 90, 10, 0, true},
		{"FIFO favors older run", "p2", "p2", 90, 10, 0, false},
		{"FIFO favors older task", "p2", "p2", 10, 90, 0, true},
		{"before aging threshold", "p2", "p3", 90, 10, 3599, true},
		{"at aging threshold", "p2", "p3", 90, 10, 3600, false},
		{"never ages into p1", "p1", "p3", 90, 10, 7200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t)
			s.Now = at(tc.now)
			s.Config.Limits.AgentSlots = 1
			q := candidate(1, tc.taskSeq, tc.taskClass)
			r := run(9, "execute", "waiting")
			r.Task.EnqueueSeq, r.Task.PriorityClass = contract.Seq(tc.runSeq), tc.runClass
			r.Attempt, r.Route, r.RetryAfter = 2, route("claude-max"), ptr(at(0))
			s.Queued, s.Runs[id(9)] = []queue.Task{q}, r
			d, waits := evaluate(t, s)
			loser := q.ID
			if tc.wantClaim {
				decision(t, d, waits, "task.claimed", q.ID, nil)
				loser = id(9)
			} else {
				decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(9)))
			}
			equal(t, "other waiter's queue position", waitFor(t, waits, loser, "priority").Position, ptr(2))
		})
	}
}

// AC-1 / FR-22. The first slice entry, the smallest UUID, and the earliest
// timestamp all lose to the lowest enqueue seq in the highest class.
func TestFR22QueuedClaimOrder(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 1
	low := candidate(1, 2, "p3")
	later := candidate(2, 40, "p1")
	first := candidate(3, 25, "p1")
	first.EnqueuedAt = at(1)
	s.Queued = []queue.Task{low, later, first}
	for _, want := range []queue.Task{first, later, low} {
		d, waits := evaluate(t, s)
		decision(t, d, waits, "task.claimed", want.ID, nil)
		p := d.Payload.(contract.EventPayloadTaskClaimed)
		equal(t, "entry stage", p.Stage, want.Stage)
		s.Queued = slices.DeleteFunc(s.Queued, func(q queue.Task) bool { return q.ID == want.ID })
	}
}

// AC-1 / FR-27. Compare complete output bytes, including ordered wait holders,
// over fresh maps and repeated evaluations of the very same snapshot.
func TestFR27DeterministicReplay(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 2
	q := candidate(1, 101, "p1")
	s.Queued = []queue.Task{q, candidate(2, 102, "p1")}
	order := []int{10, 11, 12, 13, 14}
	rng := rand.New(rand.NewPCG(27, 4))
	var first string
	for pass := 0; pass < 48; pass++ {
		rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		s.Runs = make(map[contract.UUID]queue.Run)
		for _, n := range order {
			r := run(n, "execute", "waiting")
			if n < 12 {
				r = run(n, "execute", "running")
			}
			if n == 14 {
				r = run(n, "deliver", "waiting")
			}
			s.Runs[id(n)] = r
		}
		for range 2 {
			d, waits := evaluate(t, s)
			decision(t, d, waits, "stage_run.admitted", s.Runs[id(14)].Task.ID, ptr(id(14)))
			holders := slices.Clone(waitFor(t, waits, q.ID, "agent_slots").Holders)
			slices.Sort(holders)
			equal(t, "capacity holders", holders, []contract.UUID{id(10), id(11)})
			got := encoded(t, []any{d, waits})
			if first == "" {
				first = got
			}
			equal(t, "decision and waits replay bytes", got, first)
		}
	}
}

// AC-2 / FR-34 / D-113. Insert a holder after a read-side proposal. The
// writer's next snapshot must honor the pin even with an idle second account.
func TestFR34PinnedAccountConcurrency(t *testing.T) {
	s := snapshot(t)
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	spare := s.Config.Routing.Accounts[0]
	spare.ID, spare.CredentialHome = "spare", "/accounts/spare"
	s.Config.Routing.Accounts = append(s.Config.Routing.Accounts, spare)
	r := run(1, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(30)), route("claude-max")
	s.Runs[id(1)] = r
	assertAdmit := func() {
		t.Helper()
		d, waits := evaluate(t, s)
		decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(1)))
		p := d.Payload.(contract.EventPayloadStageRunAdmitted)
		if p.Route == nil {
			t.Fatal("admission missing pinned route")
		}
		equal(t, "pinned account", p.Route.AccountID, r.Route.AccountID)
		equal(t, "pinned model", p.Route.Model, r.Route.Model)
		equal(t, "pinned effort", p.Route.Effort, r.Route.Effort)
		equal(t, "pinned CLI", p.Route.CLI, r.Route.CLI)
	}
	assertAdmit()
	for _, state := range []contract.ActiveStageRunState{"starting", "running", "stopping"} {
		s.Runs[id(2)] = run(2, "execute", state)
		d, waits := evaluate(t, s)
		if d != nil {
			t.Fatalf("admitted past %s holder: %+v", state, d)
		}
		equal(t, "busy account holder", waitFor(t, waits, id(1), "account_busy").Holders, []contract.UUID{id(2)})
	}
	holder := s.Runs[id(2)]
	holder.Route = route("spare")
	s.Runs[id(2)] = holder
	assertAdmit()
}

// AC-2 / FR-26 / D-113. Unpinned work can use the only free account.
// Committing one more run must close that admission at max_concurrent.
func TestFR26UnpinnedAccountLimit(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 4
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	spare := s.Config.Routing.Accounts[0]
	spare.ID, spare.CredentialHome, spare.MaxConcurrent = "spare", "/accounts/spare", 2
	s.Config.Routing.Accounts = append(s.Config.Routing.Accounts, spare)
	r := run(1, "execute", "waiting")
	s.Runs[id(1)], s.Runs[id(2)] = r, run(2, "execute", "running")
	holder := run(3, "execute", "starting")
	holder.Route = route("spare")
	s.Runs[id(3)] = holder
	d, waits := evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(1)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if p.Route == nil || p.Route.AccountID != "spare" {
		t.Fatalf("expected the account with free capacity, got %+v", p.Route)
	}
	holder = run(4, "execute", "running")
	holder.Route = route("spare")
	s.Runs[id(4)] = holder
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("both accounts at capacity: %+v", d)
	}
	waitFor(t, waits, id(1), "account_busy")
}

// AC-2 / FR-25 / D-113. A lease acquired after inspection excludes only
// admissions for the same repo; releasing it makes the waiter runnable again.
func TestFR25RepoLease(t *testing.T) {
	s := snapshot(t)
	r := run(3, "deliver", "waiting")
	s.Runs[id(3)] = r
	assertAdmit := func() {
		t.Helper()
		d, waits := evaluate(t, s)
		decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(3)))
		p := d.Payload.(contract.EventPayloadStageRunAdmitted)
		equal(t, "repo lease", p.RepoLease, &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"})
		equal(t, "deliver route", p.Route, (*contract.Route)(nil))
	}
	assertAdmit()
	holder := run(4, "deliver", "running")
	s.Runs[id(4)] = holder
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("second holder admitted: %+v", d)
	}
	equal(t, "repo holder", waitFor(t, waits, id(3), "repo_lease").Holders, []contract.UUID{id(4)})
	holder.RepoID = "hostres"
	s.Runs[id(4)] = holder
	assertAdmit()
}

// AC-5 / X-16 / D-123. Another enabled account keeps the candidate CLI
// available. Neither a disabled nor a missing pin may silently select it.
func TestX16DisabledAndMissingRetryPin(t *testing.T) {
	s := snapshot(t)
	r := run(1, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(30)), route("disabled")
	s.Runs[id(1)] = r
	disabled := s.Config.Routing.Accounts[0]
	disabled.ID, disabled.Enabled, disabled.CredentialHome = "disabled", false, "/accounts/disabled"
	s.Config.Routing.Accounts = append(s.Config.Routing.Accounts, disabled)
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("disabled pin admitted: %+v", d)
	}
	waitFor(t, waits, id(1), "account_disabled")

	s.Config.Routing.Accounts = s.Config.Routing.Accounts[:1]
	d, _, err := queue.Evaluate(s)
	if err == nil || d != nil {
		t.Fatalf("missing pin: decision=%+v error=%v", d, err)
	}
}

// AC-4 / FR-3 / FR-76 / D-113. Submit/claim were permitted at inspection.
// Commit the operator pause, then evaluate the current intake and schedule.
func TestFR76PauseBetweenReadAndIntake(t *testing.T) {
	s := snapshot(t)
	q := candidate(1, 1, "p2")
	s.Queued = []queue.Task{q}
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.RejectIfPaused = true
	check := func(replay bool, want contract.ErrorCode) {
		t.Helper()
		equal(t, "intake pause result", queue.CheckIntake(s, spec, replay), want)
	}
	check(false, "")
	d, waits := evaluate(t, s)
	decision(t, d, waits, "task.claimed", q.ID, nil)
	pause := switchSet(20, s.Now, "pause", ptr(1), ptr(at(120)))
	setSwitch(t, &s, pause)
	check(false, "paused")
	check(true, "")
	spec.RejectIfPaused = false
	check(false, "")
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("claim after pause: %+v", d)
	}
	w := waitFor(t, waits, q.ID, "paused")
	equal(t, "blocking switch", w.SwitchID, ptr(pause.Payload.(contract.EventPayloadSwitchSet).SwitchID))
	equal(t, "pause expiry", w.Until, ptr(at(120)))
	setSwitch(t, &s, switchSet(21, s.Now, "pause", ptr(0), nil))
	spec.RejectIfPaused = true
	check(false, "")
	d, waits = evaluate(t, s)
	decision(t, d, waits, "task.claimed", q.ID, nil)
}

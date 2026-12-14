package step4_test

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
)

// AC-1. A waiting retry and a queued task share one ranking.
func TestFR22PriorityFIFOAndAging(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		taskClass, runClass         contract.PriorityClass
		taskSeq, runSeq, now, aging int
		wantClaim                   bool
	}{
		{"priority before seq", "p1", "p2", 90, 10, 0, 3600, true},
		{"FIFO favors older run", "p2", "p2", 90, 10, 0, 3600, false},
		{"FIFO favors older task", "p2", "p2", 10, 90, 0, 3600, true},
		{"before aging threshold", "p2", "p3", 90, 10, 3599, 3600, true},
		{"at aging threshold", "p2", "p3", 90, 10, 3600, 3600, false},
		{"never ages into p1", "p1", "p3", 90, 10, 7200, 3600, true},
		{"configured aging threshold", "p2", "p3", 90, 10, 120, 120, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t)
			s.Now = at(tc.now)
			s.Config.Limits.AgingS = tc.aging
			s.Config.Limits.AgentSlots = 1
			q := candidate(1, tc.taskSeq, tc.taskClass)
			r := run(9, "execute", "waiting")
			r.Task.EnqueueSeq, r.Task.PriorityClass = contract.Seq(tc.runSeq), tc.runClass
			r.Attempt, r.Route, r.RetryAfter = 2, route("primary-account"), ptr(at(0))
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

// AC-1. The first slice entry, the smallest UUID, and the earliest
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

// AC-1. Compare complete output bytes, including ordered wait holders,
// over fresh maps and repeated evaluations of the very same snapshot.
func TestFR27DeterministicReplay(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 2
	q := candidate(1, 101, "p1")
	s.Queued = []queue.Task{q, candidate(2, 102, "p1")}
	order := []int{10, 11, 12, 13, 14, 15}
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
			if n >= 14 {
				r = run(n, "deliver", "waiting")
			}
			if n == 15 {
				// Both deliveries can take the free vault. The larger UUID is first in writer order.
				r.Task.EnqueueSeq, r.CreatedSeq = 9, 2009
			}
			s.Runs[id(n)] = r
		}
		for range 2 {
			d, waits := evaluate(t, s)
			decision(t, d, waits, "stage_run.admitted", s.Runs[id(15)].Task.ID, ptr(id(15)))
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

// AC-2. Insert a holder after a read-side proposal. The
// writer's next snapshot must honor the pin even with an idle second account.
func TestFR34PinnedAccountConcurrency(t *testing.T) {
	s := snapshot(t)
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	spare := s.Config.Routing.Accounts[0]
	spare.ID, spare.TokenFile = "spare", "/accounts/spare.token"
	s.Config.Routing.Accounts = append(s.Config.Routing.Accounts, spare)
	r := run(1, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(30)), route("primary-account")
	s.Runs[id(1)] = r
	assertAdmit := func() {
		t.Helper()
		d, waits := evaluate(t, s)
		decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(1)))
		p := d.Payload.(contract.EventPayloadStageRunAdmitted)
		if p.Route == nil {
			t.Fatal("admission missing pinned route")
		}
		if _, err := decode.Decode("faro/event.v1#/$defs/payload/stage_run_admitted", []byte(encoded(t, p))); err != nil {
			t.Fatalf("invalid pinned admission: %v", err)
		}
		equal(t, "pinned account", p.Route.AccountID, r.Route.AccountID)
		equal(t, "pinned model", p.Route.Model, r.Route.Model)
		equal(t, "pinned effort", p.Route.Effort, r.Route.Effort)
		equal(t, "pinned CLI", p.Route.CLI, r.Route.CLI)
		p.Route.AccountID = "edited-output"
		equal(t, "snapshot pin after editing the returned route", s.Runs[id(1)].Route.AccountID, contract.Key("primary-account"))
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

// AC-2. Unpinned work can use the only free account.
// Committing one more run must close that admission at max_concurrent.
func TestFR26UnpinnedAccountLimit(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 4
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	spare := s.Config.Routing.Accounts[0]
	spare.ID, spare.TokenFile, spare.MaxConcurrent = "spare", "/accounts/spare.token", 2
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

// AC-2. Place the exact match between two less specific rows
// and pass the selected execute admission to the task aggregate.
func TestFR31ExecuteRoute(t *testing.T) {
	specific := contract.Candidate{CLI: "subscription", Model: "specific-model", Effort: "medium"}
	roleDefault := contract.Candidate{CLI: "subscription", Model: "role-model", Effort: "low"}
	for _, tc := range []struct {
		name      string
		tier      contract.Tier
		roleModel *contract.Candidate
		want      contract.Route
	}{
		{"exact match", "M", nil, contract.Route{CLI: "subscription", Model: specific.Model, Effort: specific.Effort, AccountID: "primary-account", Source: "routing_table"}},
		{"wildcard fallback", "S", nil, *route("primary-account")},
		{"role default", "M", &roleDefault, contract.Route{CLI: "subscription", Model: roleDefault.Model, Effort: roleDefault.Effort, AccountID: "primary-account", Source: "role_default"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t)
			role := s.Config.Roles["research"]
			role.DefaultModel = tc.roleModel
			s.Config.Roles["research"] = role
			fallback := s.Config.Routing.Table[0].Candidates
			s.Config.Routing.Table = append(s.Config.Routing.Table,
				contract.ConfigRoutingTableElem{WorkType: "research", Stage: "execute", Tier: "M",
					Candidates: []contract.Candidate{specific, fallback[0]}},
				contract.ConfigRoutingTableElem{WorkType: "research", Stage: "*", Tier: "M", Candidates: fallback},
			)
			r := run(1, "execute", "waiting")
			r.Task.Tier = tc.tier
			s.Runs[id(1)] = r
			d, waits := evaluate(t, s)
			decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(1)))
			d.Event.ID, d.Event.Seq, d.Event.Ts = id(13000), 3000, s.Now
			state, env := researchTask(t, s, r.Task.ID, "running", "execute")
			state.Task.Record.Spec.Tier = tc.tier
			state.Runs = []task.Run{{Record: contract.StageRunRecord{ID: id(1), TaskID: r.Task.ID,
				Stage: "execute", Kind: "execute", Role: ptr(r.Task.Role), State: "waiting", Attempt: 1, CreatedAt: r.CreatedAt}}}
			out := applyTask(t, state, *d, env)
			equal(t, "admitted execute run", out.State.Runs[0].Record.State, contract.StageRunStateStarting)
			equal(t, "stored route", out.State.Runs[0].Record.Route, &tc.want)
		})
	}
}

// AC-2. A tie among the strongest matches fails in either row order.
func TestFR31AmbiguousRoutingRows(t *testing.T) {
	s := snapshot(t)
	r := run(1, "execute", "waiting")
	s.Runs[id(1)] = r
	byWorkType := contract.ConfigRoutingTableElem{WorkType: "research", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{{CLI: "subscription", Model: "work-type-model", Effort: "high"}}}
	byStage := contract.ConfigRoutingTableElem{WorkType: "*", Stage: "execute", Tier: "*",
		Candidates: []contract.Candidate{{CLI: "subscription", Model: "stage-model", Effort: "low"}}}
	for _, tc := range []struct {
		name string
		rows []contract.ConfigRoutingTableElem
	}{
		{"work type first", []contract.ConfigRoutingTableElem{byWorkType, byStage}},
		{"stage first", []contract.ConfigRoutingTableElem{byStage, byWorkType}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := s
			snap.Config.Routing.Table = tc.rows
			requireQueueError(t, snap)
		})
	}

	t.Run("unique stronger match", func(t *testing.T) {
		exact := contract.ConfigRoutingTableElem{WorkType: "research", Stage: "execute", Tier: "M",
			Candidates: []contract.Candidate{{CLI: "subscription", Model: "exact-model", Effort: "medium"}}}
		s.Config.Routing.Table = []contract.ConfigRoutingTableElem{byWorkType, byStage, exact}
		d, waits := evaluate(t, s)
		decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(1)))
		p := d.Payload.(contract.EventPayloadStageRunAdmitted)
		equal(t, "route from the strongest row", p.Route, &contract.Route{CLI: "subscription", Model: "exact-model",
			Effort: "medium", AccountID: "primary-account", Source: "routing_table"})
	})
}

// AC-2. A lease acquired after inspection excludes only
// admissions for the same repo; releasing it makes the waiter runnable again.
func TestFR25RepoLease(t *testing.T) {
	s := snapshot(t)
	first, second := run(3, "deliver", "waiting"), run(4, "deliver", "waiting")
	s.Runs[id(4)], s.Runs[id(3)] = second, first
	d, waits := evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", first.Task.ID, ptr(id(3)))
	in := *d
	in.Event.ID, in.Event.Seq, in.Event.Ts = id(13000), 3000, s.Now

	state, env := researchTask(t, s, first.Task.ID, "running", "deliver")
	source := contract.StageRunRecord{ID: id(33), TaskID: first.Task.ID, Stage: "execute", Kind: "execute", Attempt: 1,
		State: "succeeded", CreatedAt: at(0), EndedAt: ptr(at(0)), Role: ptr(contract.Key("research")), Route: route("primary-account"),
		ResultSchema: ptr(shipped.ResearchSchema), RoutingKey: ptr(contract.StageOutcomeDone),
		Result: ptr(shipped.ResearchDone[contract.StageRunRecordResult](t))}
	waiting := contract.StageRunRecord{ID: id(3), TaskID: first.Task.ID, Stage: "deliver", Kind: "deliver",
		State: "waiting", Attempt: 1, CreatedAt: first.CreatedAt}
	state.Runs = []task.Run{{Record: source}, {Record: waiting}}
	out := applyTask(t, state, in, env)
	held := out.State.Runs[1].Record
	equal(t, "admitted run", held.State, contract.StageRunStateStarting)
	equal(t, "repo fence", held.RepoLeaseFencingToken, &in.Event.Seq)
	equal(t, "commands", len(out.Commands), 1)
	c := out.Commands[0]
	equal(t, "start job", c.Record.Kind, contract.CommandKindStartJob)
	job := c.Payload.(contract.CommandPayloadStartJob).Job
	equal(t, "job run", job.StageRunID, held.ID)
	equal(t, "job fence", job.FencingToken, held.RepoLeaseFencingToken)
	equal(t, "deliver repo", job.Spec.Deliver.RepoID, contract.Key("second-brain"))
	equal(t, "deliver workspace", job.WorkspaceKind, contract.WorkspaceKindDir)
	equal(t, "delivered run", job.Spec.Deliver.SourceStageRunID, source.ID)
	first.State, first.RepoID = contract.ActiveStageRunState(held.State), job.Spec.Deliver.RepoID
	s.Runs[held.ID] = first
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("second delivery admitted with held lease: %+v", d)
	}
	equal(t, "vault holder", waitFor(t, waits, id(4), "repo_lease").Holders, []contract.UUID{held.ID})
	delete(s.Runs, held.ID) // Terminal runs leave the active snapshot.
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", second.Task.ID, ptr(id(4)))
}

// AC-5. Another enabled account keeps the candidate CLI
// available. Neither a disabled nor a missing pin may silently select it.
func TestX16DisabledAndMissingRetryPin(t *testing.T) {
	s := snapshot(t)
	r := run(1, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(30)), route("disabled")
	s.Runs[id(1)] = r
	disabled := s.Config.Routing.Accounts[0]
	disabled.ID, disabled.Enabled, disabled.TokenFile = "disabled", false, "/accounts/disabled.token"
	for _, name := range []string{"missing", "disabled"} {
		t.Run(name, func(t *testing.T) {
			snap := s
			if name == "disabled" {
				snap.Config.Routing.Accounts = append(slices.Clone(s.Config.Routing.Accounts), disabled)
			}
			requireQueueError(t, snap)
		})
	}
}

// AC-5. A backoff snapshot requires the predecessor route even when ordinary
// routing could admit the run.
func TestBackoffRetryRequiresPredecessorRoute(t *testing.T) {
	for _, source := range []contract.RouteSource{"routing_table", "role_default"} {
		t.Run(string(source), func(t *testing.T) {
			s := snapshot(t)
			spare := s.Config.Routing.Accounts[0]
			spare.ID, spare.TokenFile = "spare", "/accounts/spare.token"
			s.Config.Routing.Accounts = []contract.Account{spare}
			if source == "role_default" {
				role := s.Config.Roles["research"]
				role.DefaultModel = ptr(s.Config.Routing.Table[0].Candidates[0])
				s.Config.Roles["research"] = role
			}
			r := run(1, "execute", "waiting")
			r.Attempt = 2 // A fresh retry without backoff can use ordinary routing.
			s.Runs[id(1)] = r
			d, waits := evaluate(t, s)
			decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(1)))
			p := d.Payload.(contract.EventPayloadStageRunAdmitted)
			equal(t, "ordinary route", p.Route, &contract.Route{CLI: "subscription", Model: "primary-model",
				Effort: "high", AccountID: "spare", Source: source})

			r.RetryAfter = ptr(at(60))
			s.Runs[id(1)] = r
			t.Run("before deadline", func(t *testing.T) {
				snap := s
				snap.Now = at(59)
				requireQueueError(t, snap)
			})
			t.Run("at deadline", func(t *testing.T) {
				requireQueueError(t, s)
			})
		})
	}
}

func requireQueueError(t *testing.T, s queue.Snapshot) {
	t.Helper()
	before := encoded(t, s)
	d, _, err := queue.Evaluate(s)
	equal(t, "snapshot after failed Evaluate", encoded(t, s), before)
	if err == nil || d != nil {
		t.Fatalf("want evaluation error and no proposal, got decision=%+v error=%v", d, err)
	}
}

// AC-4. Re-evaluate a previously claimable task after the
// operator pauses claims. Work belonging to a running task can continue.
// INV-14
func TestFR76PauseStopsClaims(t *testing.T) {
	s := snapshot(t)
	q := candidate(1, 1, "p1")
	r := run(2, "execute", "waiting")
	s.Queued, s.Runs[id(2)] = []queue.Task{q}, r
	d, waits := evaluate(t, s)
	decision(t, d, waits, "task.claimed", q.ID, nil)
	pause := switchSet(20, s.Now, "pause", ptr(1), ptr(at(120)))
	setSwitch(t, &s, pause)
	// Task 25576: pause 1 is the drain. Neither the queued task nor the running task's waiting run
	// starts; each shows the paused wait naming the switch and its expiry.
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("started work while paused: %+v", d)
	}
	for _, entity := range []contract.UUID{q.ID, id(2)} {
		w := waitFor(t, waits, entity, "paused")
		equal(t, "blocking switch", w.SwitchID, ptr(pause.Payload.(contract.EventPayloadSwitchSet).SwitchID))
		equal(t, "pause expiry", w.Until, ptr(at(120)))
	}
	setSwitch(t, &s, switchSet(21, s.Now, "pause", ptr(0), nil))
	d, waits = evaluate(t, s)
	decision(t, d, waits, "task.claimed", q.ID, nil)
	s.Queued = nil
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(2)))
}

// AC-10. Reconstruct both splits from completed pause intervals. The
// first pause starts before the waiter exists; the second falls fully inside.
func TestFR91DurablePauseAttribution(t *testing.T) {
	for _, kind := range []contract.EventKind{"task.claimed", "stage_run.admitted"} {
		t.Run(string(kind), func(t *testing.T) {
			s := snapshot(t)
			setSwitch(t, &s, switchSet(10, at(0), "pause", ptr(1), nil))
			setSwitch(t, &s, switchSet(20, at(20), "pause", ptr(0), nil))
			setSwitch(t, &s, switchSet(30, at(30), "pause", ptr(1), nil))
			setSwitch(t, &s, switchSet(40, at(45), "pause", ptr(0), nil))
			r := run(1, "execute", "waiting")
			var runID *contract.UUID
			if kind == "task.claimed" {
				r.Task.EnqueuedAt = at(10)
				s.Queued = []queue.Task{r.Task}
			} else {
				r.CreatedAt = at(10)
				runID = ptr(id(1))
				s.Runs[*runID] = r
			}
			d, waits := evaluate(t, s)
			decision(t, d, waits, kind, r.Task.ID, runID)
			var split contract.WaitSplit
			var seconds int
			want := contract.WaitSplit{ContentionS: 50}
			if kind == "task.claimed" {
				want = contract.WaitSplit{PausedS: 25, ContentionS: 25}
				p := d.Payload.(contract.EventPayloadTaskClaimed)
				seconds, split = p.WaitedS, p.Wait
			} else {
				p := d.Payload.(contract.EventPayloadStageRunAdmitted)
				seconds, split = p.WaitedS, p.Wait
			}
			equal(t, "wait since this waiter was created", seconds, 50)
			equal(t, "pause history within that wait", split, want)
		})
	}
}

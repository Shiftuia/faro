package step3_test

// Random-sequence property tests with a fixed seed list (math/rand/v2 here only; the core takes no randomness). Each
// seed drives one task through a random script of claims, admits, starts, ends of every kind, lease views of every
// state with old, equal and new (gen, rev), cancels and gate answers by every actor, mostly valid and sometimes stale or
// foreign. The oracle (oracle_test.go) checks every transition, including determinism and purity. A failure names its
// seed; rerun one with  go test ./acceptance/step3 -run 'TestRandomSequences/seed=17'.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

func seeds() []uint64 {
	n := 60
	if testing.Short() {
		n = 12
	}
	out := make([]uint64, n)
	for i := range out {
		out[i] = uint64(i + 1)
	}
	return out
}

var (
	allFailureClasses = []contract.FailureClass{contract.FailureClassLimit, contract.FailureClassAuth,
		contract.FailureClassTransient, contract.FailureClassStalled, contract.FailureClassLost, contract.FailureClassSpawnError,
		contract.FailureClassLeaseLost, contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput,
		contract.FailureClassProtocolError, contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled}
	allLeaseStates = []contract.HostresLeaseState{contract.HostresLeaseStateQueued, contract.HostresLeaseStateGranted,
		contract.HostresLeaseStateDraining, contract.HostresLeaseStateReleased, contract.HostresLeaseStateExpired,
		contract.HostresLeaseStateRevoked, contract.HostresLeaseStateCancelled, contract.HostresLeaseStateRejected,
		contract.HostresLeaseStateTimedOut, contract.HostresLeaseStateUnknown}
	actors = []contract.Actor{randy, dima, agent, system}
)

// pick returns a random element.
func pick[T any](r *rand.Rand, list []T) T { return list[r.IntN(len(list))] }

// target picks the run an input names: usually the current (newest) run, sometimes an older one or a stranger.
func (w *world) target(r *rand.Rand) contract.UUID {
	if len(w.state.Runs) == 0 || r.IntN(10) == 0 {
		return uuid7(nsRunRnd, r.IntN(3)+1)
	}
	if r.IntN(5) == 0 {
		return w.state.Runs[r.IntN(len(w.state.Runs))].Record.ID
	}
	return w.last()
}

// randomInput builds one input for the current state.
func (w *world) randomInput(r *rand.Rand, sigs []contract.SHA256) task.Input {
	w.advance(time.Duration(r.IntN(400)) * time.Second)
	if r.IntN(25) == 0 {
		w.advance(6 * time.Hour) // past every backoff and deadline
	}
	if r.IntN(100) < 40 {
		if in, ok := w.progress(r); ok {
			return in
		}
	}
	run := w.target(r)
	roll := r.IntN(100)
	if w.openGate() != nil && r.IntN(3) == 0 {
		roll = 13 // a blocked task meets every kind of answer, not only the valid ones progress sends
	}
	if cur := currentRun(w.state); cur != nil && cur.Record.Kind == contract.StageKindDeliver &&
		cur.Record.State == contract.StageRunStateRunning && r.IntN(8) == 0 {
		roll = 0 // a cancel while a deliver runs (pending intent)
	}
	switch {
	case roll < 3:
		return w.cancelled()
	case roll < 5:
		return w.submitted()
	case roll < 13:
		stage := contract.Key("execute")
		if w.state.Task != nil && w.state.Task.Record.CurrentStage != nil {
			stage = *w.state.Task.Record.CurrentStage
		}
		if r.IntN(4) == 0 {
			stage = pick(r, []contract.Key{"execute", "deliver", "nope"})
		}
		return w.claimed(stage)
	case roll < 21:
		gate := uuid7(nsGateRnd, 1)
		if len(w.state.Gates) > 0 && r.IntN(6) != 0 {
			gate = w.state.Gates[r.IntN(len(w.state.Gates))].ID
			if g := w.openGate(); g != nil && r.IntN(3) != 0 {
				gate = g.ID
			}
		}
		option := pick(r, []contract.Key{"cancel", "retry", "extend_budget", "ours", "theirs", "approve"})
		var ext *int
		if r.IntN(3) == 0 {
			ext = ptr(900) // right for extend_budget, stray for the others (README rule 1)
		}
		return w.answeredExt(gate, option, pick(r, actors), ext)
	case roll < 37:
		in := w.admitted(run, r.IntN(2) == 0)
		if p := in.Payload.(contract.EventPayloadStageRunAdmitted); p.Route != nil && r.IntN(6) == 0 {
			route := *p.Route
			route.AccountID = "claude-team" // a retry must keep its route (README rule 2)
			p.Route = &route
			in.Payload = p
		}
		return in
	case roll < 53:
		var lease *contract.HostresLeaseRef
		if r.IntN(5) != 0 {
			lease = w.newLeaseRef(run)
		}
		if r.IntN(3) == 0 && w.stopJob[run] != "" {
			return w.startedByStop(run, lease)
		}
		return w.started(run, lease)
	case roll < 75:
		switch r.IntN(4) {
		case 0:
			key := w.okKey(run)
			if r.IntN(3) == 0 {
				key = map[contract.StageOutcome]contract.StageOutcome{contract.StageOutcomeDone: contract.StageOutcomeBlocked,
					contract.StageOutcomeDelivered: contract.StageOutcomeRejected}[key]
			}
			return w.endedOK(run, key)
		case 1:
			return w.endedStopped(run)
		default:
			var reset *time.Time
			class := pick(r, allFailureClasses)
			if class == contract.FailureClassLimit && r.IntN(4) != 0 { // sometimes without resets_at (README rule 1)
				reset = ptr(w.now.Add(time.Duration(r.IntN(3)+1) * time.Hour))
			}
			return w.endedFail(run, class, pick(r, sigs), reset)
		}
	case roll < 97:
		gen, rev := w.nextRev(run)
		switch r.IntN(5) {
		case 0:
			rev -= r.IntN(3) + 1 // older or equal
		case 1:
			gen++ // a history reset: a new baseline whatever the rev
			rev = r.IntN(4)
		}
		lease := w.leaseOf(run)
		if r.IntN(12) == 0 {
			w.leases++
			lease = uuid7(nsLease, w.leases) // a foreign lease
		}
		return w.observedLease(run, lease, gen, max(rev, 0), pick(r, allLeaseStates))
	default:
		return w.cancelled()
	}
}

// progress is the input that moves the task forward from its state, as the engine and worker would send it.
func (w *world) progress(r *rand.Rand) (task.Input, bool) {
	if w.state.Task == nil {
		return task.Input{}, false
	}
	switch w.state.Task.Record.State {
	case contract.TaskStateQueued:
		stage := contract.Key("execute")
		if cs := w.state.Task.Record.CurrentStage; cs != nil {
			stage = *cs
		}
		return w.claimed(stage), true
	case contract.TaskStateBlocked:
		g := w.openGate()
		if g == nil {
			return task.Input{}, false
		}
		opt := g.Options[r.IntN(len(g.Options))].ID
		var ext *int
		if opt == "extend_budget" {
			ext = ptr(900) // the option needs its amount (README rule 1)
		}
		return w.answeredExt(g.ID, opt, pick(r, []contract.Actor{randy, dima}), ext), true
	case contract.TaskStateRunning:
		cur := currentRun(w.state)
		if cur == nil {
			return task.Input{}, false
		}
		id := cur.Record.ID
		switch cur.Record.State {
		case contract.StageRunStateWaiting:
			if ra := cur.Record.RetryAfter; ra != nil {
				if at := parseTS(w.t, *ra); at.After(w.now) {
					w.now = at
				}
			}
			return w.admitted(id, cur.Record.Kind == contract.StageKindDeliver), true
		case contract.StageRunStateStarting:
			return w.started(id, w.newLeaseRef(id)), true
		case contract.StageRunStateRunning, contract.StageRunStateStopping:
			if cur.Record.State == contract.StageRunStateStopping && cur.Record.StartedAt == nil && r.IntN(2) == 0 {
				return w.startedByStop(id, w.newLeaseRef(id)), true
			}
			switch n := r.IntN(10); {
			case n < 6:
				return w.endedOK(id, w.okKey(id)), true
			case n < 7 && cur.Record.StopCause != nil && *cur.Record.StopCause == contract.StopCauseCancel:
				return w.endedStopped(id), true
			default:
				return w.endedFail(id, pick(r, allFailureClasses), w.sig(), ptr(w.now.Add(time.Hour))), true
			}
		case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		}
	case contract.TaskStateDone, contract.TaskStateCancelled:
	}
	return task.Input{}, false
}

// runScript drives one seed and returns the outputs' JSON, for the determinism check.
func runScript(t *testing.T, seed uint64, steps int) []byte {
	r := rand.New(rand.NewPCG(seed, 0x5eed))
	w := newWorld(t)
	sigs := []contract.SHA256{w.sig(), w.sig(), w.sig()}
	var trace bytes.Buffer
	w.accept(w.submitted())
	terminalSteps := 0
	for i := 0; i < steps && terminalSteps < 6; i++ {
		in := w.randomInput(r, sigs)
		res := w.try(in)
		if res.err != nil {
			t.Fatalf("seed %d step %d: %s returned an error for a contract-valid input: %v", seed, i, in.Event.Kind, res.err)
		}
		trace.Write(mustJSON(t, res.out))
		if t.Failed() {
			t.Fatalf("seed %d failed at step %d", seed, i)
		}
		if s := w.state.Task.Record.State; s == contract.TaskStateDone || s == contract.TaskStateCancelled {
			terminalSteps++
		}
	}
	return trace.Bytes()
}

// TestRandomSequences: the oracle holds after every transition of every seeded script. Spec: brief f3-03a (random
// sequences with a fixed seed list; invariants: terminal absorbing, cancel wins at ended, rev monotonic, at most one
// open run, …); FR-27; NFR-8.
func TestRandomSequences(t *testing.T) {
	reached := map[string]bool{}
	for _, seed := range seeds() {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			runScript(t, seed, 120)
		})
	}
	// The scripts must reach the interesting states, or the oracle checks little. Re-run the seeds and collect (all
	// 60 even with -short: this pass is what proves the generator reaches them).
	for seed := uint64(1); seed <= 60; seed++ {
		r := rand.New(rand.NewPCG(seed, 0x5eed))
		w := newWorld(t)
		sigs := []contract.SHA256{w.sig(), w.sig(), w.sig()}
		w.accept(w.submitted())
		for i := 0; i < 120; i++ {
			res := w.try(w.randomInput(r, sigs))
			if res.err != nil {
				break
			}
			reached["task:"+string(w.state.Task.Record.State)] = true
			for _, run := range w.state.Runs {
				reached["run:"+string(run.Record.State)] = true
				if run.Record.StopCause != nil {
					reached["cause:"+string(*run.Record.StopCause)] = true
				}
			}
			if w.state.Task.Record.PendingIntent != nil {
				reached["pending_intent"] = true
			}
			if rej := rejection(res.out); rej != nil {
				reached["reject:"+string(rej.ReasonCode)] = true
			}
		}
	}
	for _, want := range []string{"task:queued", "task:running", "task:blocked", "task:done", "task:cancelled",
		"run:waiting", "run:starting", "run:running", "run:stopping", "run:succeeded", "run:failed", "run:stopped",
		"cause:cancel", "cause:lease_lost", "pending_intent", "reject:invalid_transition", "reject:stale_run",
		"reject:unknown_entity", "reject:gate_closed", "reject:unknown_option", "reject:not_allowed_actor", "reject:schema_invalid"} {
		if !reached[want] {
			t.Errorf("no seed reached %s; the generator is too weak", want)
		}
	}
}

// TestDeterminism: the same script gives byte-equal outputs on every run; maps in inputs (result bodies, config
// roles, loader files) never leak their iteration order. Spec: FR-27; ADR-0001 §2 ("the same inputs give byte-equal
// outputs"; replay with shuffled map order); brief f3-03a.
func TestDeterminism(t *testing.T) {
	for _, seed := range seeds()[:5] {
		a, b := runScript(t, seed, 120), runScript(t, seed, 120)
		if !bytes.Equal(a, b) {
			t.Fatalf("seed %d: two runs of the same script differ", seed)
		}
	}

	// Shuffled maps: the same transition applied to states and inputs whose maps were rebuilt in other orders. Go
	// randomises map iteration per range statement, so repeating catches output that depends on it.
	w := newWorld(t)
	r1 := w.toRunning()
	in := w.endedOK(r1, contract.StageOutcomeBlocked)
	env := w.env
	env.Config.Roles = contract.ConfigRoles{}
	for _, name := range []string{"dev", "ops", "writer", "reviewer", "scout", "critic"} {
		env.Config.Roles[name] = contract.RoleBridge{PermissionCeiling: []contract.Permission{contract.PermissionRo},
			WorkTypes: []contract.Key{"research"}}
	}
	var first []byte
	for i := 0; i < 30; i++ {
		s := cloneState(t, w.state)
		inCopy := in
		p := in.Payload.(contract.EventPayloadStageRunEnded)
		var body map[string]any
		if err := json.Unmarshal(mustJSON(t, p.Result.Body), &body); err != nil {
			t.Fatal(err)
		}
		res := *p.Result
		res.Body = body
		p.Result = &res
		inCopy.Payload = p
		out, err := task.Apply(s, inCopy, env, newIDs(nsDerived))
		if err != nil {
			t.Fatal(err)
		}
		got := mustJSON(t, out)
		if first == nil {
			first = got
		} else if !bytes.Equal(first, got) {
			t.Fatalf("run %d: output differs with the same inputs (map iteration order leaks into the output)", i)
		}
	}

	files := map[string][]byte{"research.json": researchBytes(t)}
	var second map[string]any
	if err := json.Unmarshal(researchBytes(t), &second); err != nil {
		t.Fatal(err)
	}
	second["name"] = "research2"
	second["intake"].(map[string]any)["aliases"] = []any{}
	files["research2.json"] = mustJSON(t, second)
	var ref []byte
	for i := 0; i < 20; i++ {
		decls, err := worktype.Load(files)
		if err != nil {
			t.Fatal(err)
		}
		got := mustJSON(t, decls)
		if ref == nil {
			ref = got
		} else if !bytes.Equal(ref, got) {
			t.Fatalf("worktype.Load is not deterministic over its file map")
		}
	}
}

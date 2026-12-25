package step3_test

// Table tests per transition (brief f3-03a). The pair list is generated from the contract enums: the input kinds of
// event.v1 ($defs/kind and x-faro-origin), the task states (common.v1 task_state) and the run states (common.v1
// stage_run_state). Every (fixture state, input) pair must be classified below, either as a defined transition or as
// an explicit rejection, so a new state or input kind fails TestEveryPairIsClassified until someone classifies it.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// taskKinds are the inputs core/task applies (the column-owner table); opsKinds go to core/ops or the engine.
var (
	taskKinds = []contract.EventKind{contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled,
		contract.EventKindTaskClaimed, contract.EventKindGateAnswered, contract.EventKindStageRunAdmitted,
		contract.EventKindStageRunStarted, contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved,
		contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet,
		contract.EventKindTaskArchived, contract.EventKindStageRunBatched}
	opsKinds = []contract.EventKind{contract.EventKindSwitchSet, contract.EventKindCommandFinished,
		contract.EventKindConfigApplied, contract.EventKindAlertRaised, contract.EventKindAlertCleared,
		contract.EventKindBrokerEventImported, contract.EventKindStageRunUnitQuiesced, contract.EventKindDigestComposed,
		contract.EventKindQuotaProbed}
	derivedKinds = []contract.EventKind{contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated,
		contract.EventKindGateOpened, contract.EventKindGateClosed, contract.EventKindEventRejected}
)

// fixture is a state reached through accepted inputs, plus the run that run-targeted inputs name ("" = a run id
// that does not exist).
type fixture struct {
	name  string
	build func(w *world) contract.UUID
}

var unknownRun = uuid7(nsRunRnd, 1)

func fixtures() []fixture {
	execWaiting := func(w *world) contract.UUID {
		w.accept(w.submitted())
		w.advance(time.Second)
		w.accept(w.claimed("execute"))
		return w.last()
	}
	execStarting := func(w *world) contract.UUID {
		r := execWaiting(w)
		w.advance(time.Second)
		w.accept(w.admitted(r, false))
		return r
	}
	deliverWaiting := func(w *world) contract.UUID {
		r := w.toRunning()
		w.accept(w.endedOK(r, contract.StageOutcomeDone))
		return w.last()
	}
	deliverRunning := func(w *world) contract.UUID { _, d := w.toDeliverRunning(); return d }
	then := func(base func(*world) contract.UUID, step func(w *world, r contract.UUID)) func(*world) contract.UUID {
		return func(w *world) contract.UUID {
			r := base(w)
			w.advance(time.Second)
			step(w, r)
			return r
		}
	}
	cancel := func(w *world, _ contract.UUID) { w.accept(w.cancelled()) }
	lose := func(state capacitySample) func(w *world, r contract.UUID) {
		return func(w *world, r contract.UUID) {
			gen, rev := w.nextRev(r)
			w.accept(w.observed(r, gen, rev, state))
		}
	}
	return []fixture{
		{"absent", func(w *world) contract.UUID { return unknownRun }},
		{"backlog", func(w *world) contract.UUID { w.accept(w.submittedHeld()); return unknownRun }},
		{"queued", func(w *world) contract.UUID { w.accept(w.submitted()); return unknownRun }},
		{"exec-waiting", execWaiting},
		{"exec-starting", execStarting},
		{"exec-running", func(w *world) contract.UUID { return w.toRunning() }},
		{"exec-stopping-cancel", then(func(w *world) contract.UUID { return w.toRunning() }, cancel)},
		{"exec-stopping-unstarted", then(execStarting, cancel)},
		{"exec-stopping-lost", then(func(w *world) contract.UUID { return w.toRunning() }, lose(capacityLost))},
		{"exec-retry-waiting", func(w *world) contract.UUID {
			r := w.toRunning()
			w.accept(w.endedFail(r, contract.FailureClassLimit, w.sig(), ptr(w.now.Add(5*time.Hour))))
			return w.last()
		}},
		{"deliver-waiting", deliverWaiting},
		{"deliver-starting", then(deliverWaiting, func(w *world, r contract.UUID) { w.accept(w.admitted(r, true)) })},
		{"deliver-running", deliverRunning},
		{"deliver-pending-cancel", then(deliverRunning, cancel)},
		{"deliver-stopping-lost", then(deliverRunning, lose(capacityRevoked))},
		{"blocked-decision", func(w *world) contract.UUID {
			r := w.toRunning()
			w.accept(w.endedOK(r, contract.StageOutcomeBlocked))
			return r
		}},
		{"blocked-failure", func(w *world) contract.UUID {
			r := w.toRunning()
			w.accept(w.endedFail(r, contract.FailureClassAuth, w.sig(), nil))
			return r
		}},
		{"done", func(w *world) contract.UUID {
			_, d := w.toDeliverRunning()
			w.accept(w.endedOK(d, contract.StageOutcomeDelivered))
			return d
		}},
		{"cancelled-queued", func(w *world) contract.UUID {
			w.accept(w.submitted())
			w.accept(w.cancelled())
			return unknownRun
		}},
		{"cancelled-stopped", then(execWaiting, cancel)},
	}
}

// variant is one input shape; make builds it for a fixture's world and target run.
type variant struct {
	name string
	kind contract.EventKind
	make func(w *world, target contract.UUID) task.Input
}

func variants() []variant {
	v := []variant{
		{"submitted", contract.EventKindTaskSubmitted, func(w *world, _ contract.UUID) task.Input { return w.submitted() }},
		{"cancelled", contract.EventKindTaskCancelled, func(w *world, _ contract.UUID) task.Input { return w.cancelled() }},
		{"claimed", contract.EventKindTaskClaimed, func(w *world, _ contract.UUID) task.Input {
			stage := contract.Key("execute")
			if w.state.Task != nil && w.state.Task.Record.CurrentStage != nil {
				stage = *w.state.Task.Record.CurrentStage
			}
			return w.claimed(stage)
		}},
		{"answered", contract.EventKindGateAnswered, func(w *world, _ contract.UUID) task.Input {
			g := w.openGate()
			switch {
			case g == nil:
				return w.answered(uuid7(nsGateRnd, 1), "cancel", reviewer)
			case g.Kind == contract.GateKindDecision:
				return w.answered(g.ID, "ours", reviewer)
			default:
				return w.answered(g.ID, "retry", reviewer)
			}
		}},
		// admitted is the admit a decision would propose: a deliver takes its repo lease (README rule 2, R3-1);
		// admitted-unfenced omits it.
		{"admitted", contract.EventKindStageRunAdmitted, func(w *world, r contract.UUID) task.Input {
			return w.admitted(r, w.kindOf(r) == contract.StageKindDeliver)
		}},
		{"admitted-unfenced", contract.EventKindStageRunAdmitted, func(w *world, r contract.UUID) task.Input { return w.admitted(r, false) }},
		{"started", contract.EventKindStageRunStarted, func(w *world, r contract.UUID) task.Input { return w.started(r, w.newLeaseRef(r)) }},
		{"ended-ok", contract.EventKindStageRunEnded, func(w *world, r contract.UUID) task.Input { return w.endedOK(r, w.okKey(r)) }},
		{"ended-failed", contract.EventKindStageRunEnded, func(w *world, r contract.UUID) task.Input {
			return w.endedFail(r, contract.FailureClassTransient, w.sig(), nil)
		}},
		{"ended-stopped", contract.EventKindStageRunEnded, func(w *world, r contract.UUID) task.Input { return w.endedStopped(r) }},
		{"lease-draining", contract.EventKindStageRunCapacityObserved, func(w *world, r contract.UUID) task.Input {
			gen, rev := w.nextRev(r)
			return w.observed(r, gen, rev, capacityLost)
		}},
		// The backlog's inputs never name a run. labelled adds a label the task lacks and removes one it lacks;
		// priority-set picks a class other than the submitted p2.
		{"released", contract.EventKindTaskReleased, func(w *world, _ contract.UUID) task.Input { return w.released() }},
		{"labelled", contract.EventKindTaskLabelled, func(w *world, _ contract.UUID) task.Input {
			return w.labelled([]contract.TaskLabel{"triage"}, []contract.TaskLabel{"stale"})
		}},
		{"priority-set", contract.EventKindTaskPrioritySet, func(w *world, _ contract.UUID) task.Input {
			return w.prioritySet(contract.PriorityClassP1)
		}},
		{"archived", contract.EventKindTaskArchived, func(w *world, _ contract.UUID) task.Input { return w.archived() }},
		{"batch-joined", contract.EventKindStageRunBatched, func(w *world, r contract.UUID) task.Input {
			return w.in(contract.EventKindStageRunBatched, &r, system, contract.EventPayloadStageRunBatched{
				Change: contract.LandingBatchChangeJoined, BatchID: uuid7(nsTask, 99)})
		}},
	}
	return v
}

// exp is the classification of one pair.
type exp struct {
	reject []contract.RejectReason
	task   contract.TaskState     // the task state after
	run    contract.StageRunState // the target run's state after ("" = not checked)
	events []string               // derived kinds, sorted
	cmds   []string               // command kinds, sorted
}

func rej(r ...contract.RejectReason) exp { return exp{reject: r} }

func ok(taskState contract.TaskState, run contract.StageRunState, events []string, cmds ...string) exp {
	slices.Sort(events)
	slices.Sort(cmds)
	return exp{task: taskState, run: run, events: events, cmds: cmds}
}

func ev(kinds ...string) []string { return kinds }

const (
	tsc  = "task.state_changed"
	src  = "stage_run.created"
	gcl  = "gate.closed"
	stop = "stop_job"
	strt = "start_job"
)

var (
	X = rej(contract.RejectReasonInvalidTransition)
	U = rej(contract.RejectReasonUnknownEntity)
	S = rej(contract.RejectReasonStaleRun)
)

const (
	backlog   = contract.TaskStateBacklog
	queued    = contract.TaskStateQueued
	running   = contract.TaskStateRunning
	blocked   = contract.TaskStateBlocked
	done      = contract.TaskStateDone
	cancelled = contract.TaskStateCancelled

	waiting   = contract.StageRunStateWaiting
	starting  = contract.StageRunStateStarting
	rRunning  = contract.StageRunStateRunning
	stopping  = contract.StageRunStateStopping
	succeeded = contract.StageRunStateSucceeded
	failed    = contract.StageRunStateFailed
	stopped   = contract.StageRunStateStopped
)

// unfencedDiffers lists the fixtures where an admit without a repo lease is classified differently from the proposed
// admit: only a waiting deliver, which must take the vault repo lease (README rule 2, review 0007 R3-1). Everywhere
// else the row of "admitted-unfenced" is the row of "admitted".
var unfencedDiffers = map[string]exp{"deliver-waiting": X}

func withUnfenced(t map[string]map[string]exp) map[string]map[string]exp {
	for name, rows := range t {
		if e, ok := unfencedDiffers[name]; ok {
			rows["admitted-unfenced"] = e
		} else if e, ok := rows["admitted"]; ok {
			rows["admitted-unfenced"] = e
		}
	}
	return t
}

// table classifies every (fixture, variant) pair. Rows follow the task and stage-run lifecycles as pinned in the step-3
// reference; the backlog's inputs follow task-lifecycle "Backlog and release", "Labels and priority edits" and "Archive":
// only a backlog task is released or reclassed, labels change in any state and never the state, and only a closed task
// is archived.
var table = withUnfenced(map[string]map[string]exp{
	"absent": {"submitted": ok(queued, "", ev(tsc)), "cancelled": U, "claimed": U, "answered": U, "admitted": U,
		"started": U, "ended-ok": U, "ended-failed": U, "ended-stopped": U, "lease-draining": U,
		"released": U, "labelled": U, "priority-set": U, "archived": U, "batch-joined": U},
	"backlog": {"submitted": X, "cancelled": ok(cancelled, "", ev(tsc)), "claimed": X, "answered": U, "admitted": U,
		"started": U, "ended-ok": U, "ended-failed": U, "ended-stopped": U, "lease-draining": U,
		"released": ok(queued, "", ev(tsc)), "labelled": ok(backlog, "", nil), "priority-set": ok(backlog, "", nil),
		"archived": X, "batch-joined": U},
	"queued": {"submitted": X, "cancelled": ok(cancelled, "", ev(tsc)), "claimed": ok(running, "", ev(tsc, src)),
		"answered": U, "admitted": U, "started": U, "ended-ok": U, "ended-failed": U, "ended-stopped": U, "lease-draining": U,
		"released": X, "labelled": ok(queued, "", nil), "priority-set": X, "archived": X, "batch-joined": U},
	"exec-waiting": {"submitted": X, "cancelled": ok(cancelled, stopped, ev(tsc)), "claimed": X, "answered": U,
		"admitted": ok(running, starting, nil, strt), "started": S, "ended-ok": S, "ended-failed": S, "ended-stopped": S,
		"lease-draining": S, "released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": ok(running, waiting, nil)},
	"exec-starting": {"submitted": X, "cancelled": ok(running, stopping, nil, stop), "claimed": X, "answered": U,
		"admitted": X, "started": ok(running, rRunning, nil), "ended-ok": ok(running, succeeded, ev(src)),
		"ended-failed": ok(running, failed, ev(src)), "ended-stopped": X, "lease-draining": ok(running, stopping, nil, stop),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"exec-running": {"submitted": X, "cancelled": ok(running, stopping, nil, stop), "claimed": X, "answered": U,
		"admitted": X, "started": S, "ended-ok": ok(running, succeeded, ev(src)), "ended-failed": ok(running, failed, ev(src)),
		"ended-stopped": X, "lease-draining": ok(running, stopping, nil, stop),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"exec-stopping-cancel": {"submitted": X, "cancelled": X, "claimed": X, "answered": U, "admitted": X, "started": S,
		"ended-ok": ok(cancelled, succeeded, ev(tsc)), "ended-failed": ok(cancelled, failed, ev(tsc)),
		"ended-stopped": ok(cancelled, stopped, ev(tsc)), "lease-draining": ok(running, stopping, nil),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"exec-stopping-unstarted": {"submitted": X, "cancelled": X, "claimed": X, "answered": U, "admitted": X,
		"started": ok(running, stopping, nil), "ended-ok": ok(cancelled, succeeded, ev(tsc)),
		"ended-failed": ok(cancelled, failed, ev(tsc)), "ended-stopped": ok(cancelled, stopped, ev(tsc)),
		"lease-draining": ok(running, stopping, nil), "released": X, "labelled": ok(running, "", nil), "priority-set": X,
		"archived": X, "batch-joined": X},
	"exec-stopping-lost": {"submitted": X, "cancelled": ok(running, stopping, nil), "claimed": X, "answered": U,
		"admitted": X, "started": S, "ended-ok": ok(running, succeeded, ev(src)), "ended-failed": ok(running, failed, ev(src)),
		"ended-stopped": X, "lease-draining": ok(running, stopping, nil),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"exec-retry-waiting": {"submitted": X, "cancelled": ok(cancelled, stopped, ev(tsc)), "claimed": X, "answered": U,
		"admitted": X, "started": S, "ended-ok": S, "ended-failed": S, "ended-stopped": S, "lease-draining": S,
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": ok(running, waiting, nil)},
	"deliver-waiting": {"submitted": X, "cancelled": ok(cancelled, stopped, ev(tsc)), "claimed": X, "answered": U,
		"admitted": ok(running, starting, nil, strt), "started": S, "ended-ok": S, "ended-failed": S, "ended-stopped": S,
		"lease-draining": S, "released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": ok(running, waiting, nil)},
	"deliver-starting": {"submitted": X, "cancelled": ok(running, stopping, nil, stop), "claimed": X, "answered": U,
		"admitted": X, "started": ok(running, rRunning, nil), "ended-ok": ok(done, succeeded, ev(tsc)),
		"ended-failed": ok(running, failed, ev(src)), "ended-stopped": X, "lease-draining": ok(running, stopping, nil, stop),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"deliver-running": {"submitted": X, "cancelled": ok(running, rRunning, nil), "claimed": X, "answered": U,
		"admitted": X, "started": S, "ended-ok": ok(done, succeeded, ev(tsc)), "ended-failed": ok(running, failed, ev(src)),
		"ended-stopped": X, "lease-draining": ok(running, stopping, nil, stop),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"deliver-pending-cancel": {"submitted": X, "cancelled": X, "claimed": X, "answered": U, "admitted": X, "started": S,
		"ended-ok": ok(cancelled, succeeded, ev(tsc)), "ended-failed": ok(cancelled, failed, ev(tsc)), "ended-stopped": X,
		"lease-draining": ok(running, stopping, nil, stop), "released": X, "labelled": ok(running, "", nil),
		"priority-set": X, "archived": X, "batch-joined": X},
	"deliver-stopping-lost": {"submitted": X, "cancelled": ok(running, stopping, nil), "claimed": X, "answered": U,
		"admitted": X, "started": S, "ended-ok": ok(done, succeeded, ev(tsc)), "ended-failed": ok(running, failed, ev(src)),
		"ended-stopped": X, "lease-draining": ok(running, stopping, nil),
		"released": X, "labelled": ok(running, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"blocked-decision": {"submitted": X, "cancelled": ok(cancelled, succeeded, ev(gcl, tsc)), "claimed": X,
		"answered": ok(queued, succeeded, ev(gcl, tsc)), "admitted": X, "started": S, "ended-ok": S, "ended-failed": S,
		"ended-stopped": S, "lease-draining": ok(blocked, succeeded, nil),
		"released": X, "labelled": ok(blocked, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"blocked-failure": {"submitted": X, "cancelled": ok(cancelled, failed, ev(gcl, tsc)), "claimed": X,
		"answered": ok(queued, failed, ev(gcl, tsc)), "admitted": X, "started": S, "ended-ok": S, "ended-failed": S,
		"ended-stopped": S, "lease-draining": ok(blocked, failed, nil),
		"released": X, "labelled": ok(blocked, "", nil), "priority-set": X, "archived": X, "batch-joined": X},
	"done": {"submitted": X, "cancelled": X, "claimed": X, "answered": X, "admitted": X, "started": X, "ended-ok": X,
		"ended-failed": X, "ended-stopped": X, "lease-draining": ok(done, succeeded, nil),
		"released": X, "labelled": ok(done, "", nil), "priority-set": X, "archived": ok(done, "", nil), "batch-joined": X},
	"cancelled-queued": {"submitted": X, "cancelled": X, "claimed": X, "answered": X, "admitted": U, "started": U,
		"ended-ok": U, "ended-failed": U, "ended-stopped": U, "lease-draining": U,
		"released": X, "labelled": ok(cancelled, "", nil), "priority-set": X, "archived": ok(cancelled, "", nil), "batch-joined": U},
	"cancelled-stopped": {"submitted": X, "cancelled": X, "claimed": X, "answered": X, "admitted": X, "started": X,
		"ended-ok": X, "ended-failed": X, "ended-stopped": X, "lease-draining": S,
		"released": X, "labelled": ok(cancelled, "", nil), "priority-set": X, "archived": ok(cancelled, "", nil), "batch-joined": X},
})

// TestEveryPairIsClassified: every input kind of event.v1 is routed (task, ops or derived), every task-kind has a
// variant, every task state (plus "no task") and every run state is reached by a fixture, and every (fixture,
// variant) pair has a row.
func TestEveryPairIsClassified(t *testing.T) {
	kinds := schemaEnum(t, "event.v1.json", "$defs", "kind")
	origin, _ := schemaJSON(t, "event.v1.json")["x-faro-origin"].(map[string]any)
	routed := map[string]string{}
	for _, k := range taskKinds {
		routed[string(k)] = "task"
	}
	for _, k := range opsKinds {
		routed[string(k)] = "input"
	}
	for _, k := range derivedKinds {
		routed[string(k)] = "derived"
	}
	vs := variants()
	for _, k := range kinds {
		switch routed[k] {
		case "":
			t.Errorf("event kind %s is not classified as a core/task input, an ops/engine input or a derived kind", k)
		case "derived":
			if origin[k] != "derived" {
				t.Errorf("kind %s: x-faro-origin %v, this test says derived", k, origin[k])
			}
		default:
			if origin[k] != "input" {
				t.Errorf("kind %s: x-faro-origin %v, this test says input", k, origin[k])
			}
		}
		if routed[k] == "task" && !slices.ContainsFunc(vs, func(v variant) bool { return string(v.kind) == k }) {
			t.Errorf("task input kind %s has no variant in the table", k)
		}
	}
	if len(routed) != len(kinds) {
		t.Errorf("the test routes %d kinds, the schema has %d", len(routed), len(kinds))
	}

	taskStates := map[string]bool{}
	runStates := map[string]bool{}
	for _, f := range fixtures() {
		w := newWorld(t)
		target := f.build(w)
		if w.state.Task == nil {
			taskStates["absent"] = true
		} else {
			taskStates[string(w.state.Task.Record.State)] = true
		}
		if r := w.find(target); r != nil {
			runStates[string(r.State)] = true
		}
		rows, ok := table[f.name]
		if !ok {
			t.Errorf("fixture %s has no table rows", f.name)
			continue
		}
		for _, v := range vs {
			if _, ok := rows[v.name]; !ok {
				t.Errorf("pair (%s, %s) is not classified", f.name, v.name)
			}
		}
		if len(rows) != len(vs) {
			t.Errorf("fixture %s has %d rows for %d variants", f.name, len(rows), len(vs))
		}
	}
	for _, s := range append([]string{"absent"}, schemaEnum(t, "common.v1.json", "$defs", "task_state")...) {
		if !taskStates[s] {
			t.Errorf("no fixture reaches task state %s", s)
		}
	}
	for _, s := range schemaEnum(t, "common.v1.json", "$defs", "stage_run_state") {
		if !runStates[s] {
			t.Errorf("no fixture targets a run in state %s", s)
		}
	}
	if len(table) != len(fixtures()) {
		t.Errorf("the table has %d fixtures, fixtures() %d", len(table), len(fixtures()))
	}
}

// TestTransitionTable applies every classified pair to its fixture and checks the outcome; the oracle runs on each.
func TestTransitionTable(t *testing.T) {
	for _, f := range fixtures() {
		for _, v := range variants() {
			want, ok := table[f.name][v.name]
			if !ok {
				continue // TestEveryPairIsClassified reports it
			}
			t.Run(f.name+"/"+v.name, func(t *testing.T) {
				w := newWorld(t)
				target := f.build(w)
				w.advance(time.Second)
				in := v.make(w, target)
				if want.reject != nil {
					w.reject(in, want.reject...)
					return
				}
				r := w.accept(in)
				if w.state.Task == nil || w.state.Task.Record.State != want.task {
					got := "absent"
					if w.state.Task != nil {
						got = string(w.state.Task.Record.State)
					}
					t.Errorf("task %s, want %s", got, want.task)
				}
				if want.run != "" {
					if run := w.find(target); run == nil || run.State != want.run {
						t.Errorf("target run state %v, want %s", run, want.run)
					}
				}
				events, cmds := kindsOf(r.out)
				if strings.Join(events, ",") != strings.Join(want.events, ",") {
					t.Errorf("derived %v, want %v", events, want.events)
				}
				if strings.Join(cmds, ",") != strings.Join(want.cmds, ",") {
					t.Errorf("commands %v, want %v", cmds, want.cmds)
				}
			})
		}
	}
}

// zeroPayload is a payload of the kind's Go type, for kinds core/task must refuse.
func zeroPayload(kind contract.EventKind) any {
	switch kind {
	case contract.EventKindSwitchSet:
		return contract.EventPayloadSwitchSet{}
	case contract.EventKindCommandFinished:
		return contract.EventPayloadCommandFinished{}
	case contract.EventKindConfigApplied:
		return contract.EventPayloadConfigApplied{}
	case contract.EventKindAlertRaised:
		return contract.EventPayloadAlertRaised{}
	case contract.EventKindAlertCleared:
		return contract.EventPayloadAlertCleared{}
	case contract.EventKindBrokerEventImported:
		return contract.EventPayloadBrokerEventImported{}
	case contract.EventKindStageRunUnitQuiesced:
		return contract.EventPayloadStageRunUnitQuiesced{}
	case contract.EventKindDigestComposed:
		return contract.EventPayloadDigestComposed{}
	case contract.EventKindQuotaProbed:
		return contract.EventPayloadQuotaProbed{}
	case contract.EventKindTaskStateChanged:
		return contract.EventPayloadTaskStateChanged{}
	case contract.EventKindStageRunCreated:
		return contract.EventPayloadStageRunCreated{}
	case contract.EventKindGateOpened:
		return contract.EventPayloadGateOpened{}
	case contract.EventKindGateClosed:
		return contract.EventPayloadGateClosed{}
	case contract.EventKindEventRejected:
		return contract.EventPayloadEventRejected{}
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindTaskClaimed,
		contract.EventKindGateAnswered, contract.EventKindStageRunAdmitted, contract.EventKindStageRunStarted,
		contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved,
		contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet, contract.EventKindTaskArchived,
		contract.EventKindStageRunBatched:
	}
	return nil
}

// TestNonTaskInputsFailClosed: kinds core/task does not apply, unknown kinds, payloads of the wrong type, a missing
// or foreign task id, and unknown enum values in the state are errors with a zero Output, in every fixture.
func TestNonTaskInputsFailClosed(t *testing.T) {
	for _, f := range fixtures() {
		t.Run(f.name, func(t *testing.T) {
			w := newWorld(t)
			target := f.build(w)
			mustErr := func(what string, in task.Input) {
				t.Helper()
				if r := w.try(in); r.err == nil {
					t.Errorf("%s: no error (%s)", what, describe(in, r.out))
				}
			}
			for _, k := range append(slices.Clone(opsKinds), derivedKinds...) {
				mustErr("kind "+string(k), w.in(k, ptr(target), system, zeroPayload(k)))
			}
			mustErr("unknown kind", w.in("integration.landed", ptr(target), system, contract.EventPayloadTaskCancelled{Reason: "x"}))
			wrong := w.cancelled()
			wrong.Payload = contract.EventPayloadTaskClaimed{Stage: "execute"}
			mustErr("payload of another kind", wrong)
			crossed := w.labelled([]contract.TaskLabel{"triage"}, nil)
			crossed.Payload = contract.EventPayloadTaskReleased{WorkType: loadResearch(t).Ref}
			mustErr("task.labelled carrying a release payload", crossed)
			pointer := w.cancelled()
			pointer.Payload = &contract.EventPayloadTaskCancelled{Reason: "x"}
			mustErr("pointer payload", pointer)
			noTask := w.cancelled()
			noTask.Event.TaskID = nil
			mustErr("nil task_id", noTask)
			if w.state.Task != nil {
				foreign := w.cancelled()
				foreign.Event.TaskID = ptr(uuid7(nsTask, 2))
				mustErr("foreign task_id", foreign)
				bad := w.clone()
				bad.state.Task.Record.State = "paused"
				if r := bad.try(bad.cancelled()); r.err == nil {
					t.Errorf("unknown task state: no error")
				}
				if len(bad.state.Runs) > 0 {
					bad = w.clone()
					bad.state.Runs[len(bad.state.Runs)-1].Record.State = "held"
					if r := bad.try(bad.cancelled()); r.err == nil {
						t.Errorf("unknown run state: no error")
					}
				}
			}
		})
	}
}

package step3_test

// The invariant oracle. checkedApply runs task.Apply, then checks purity and determinism (a second Apply on a deep
// copy of the state with an equal IDSource must give byte-equal output; the input state must not change) and every
// invariant below. It runs after every transition of every test in this package.

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/task"
)

func checkedApply(t *testing.T, s task.State, in task.Input, env task.Env, ids *fakeIDs, log []string) (task.Output, error) {
	t.Helper()
	before, inputBefore := mustJSON(t, s), mustJSON(t, in)
	idsCopy := &fakeIDs{ns: ids.ns, n: ids.n, issued: slices.Clone(ids.issued)}
	mark := len(ids.issued)
	out, err := task.Apply(s, in, env, ids)
	if !bytes.Equal(mustJSON(t, s), before) {
		t.Errorf("%s: Apply modified its input state", in.Event.Kind)
	}
	if !bytes.Equal(mustJSON(t, in), inputBefore) {
		t.Errorf("%s: Apply modified its input", in.Event.Kind)
	}
	idsThird := &fakeIDs{ns: idsCopy.ns, n: idsCopy.n}
	out2, err2 := task.Apply(deepCopy(s), in, env, idsCopy)
	if (err == nil) != (err2 == nil) || !bytes.Equal(mustJSON(t, out), mustJSON(t, out2)) {
		t.Errorf("%s: Apply is not deterministic (same state, input and ids gave different output)", in.Event.Kind)
	}
	// Rule 4: no returned value aliases an input. A third Apply runs on deep copies of the state and the input; every
	// value reachable from its output is overwritten after Apply returned, and neither copy may change.
	s3, in3 := deepCopy(s), deepCopy(in)
	s3Before, in3Before := mustJSON(t, s3), mustJSON(t, in3)
	out3, _ := task.Apply(s3, in3, env, idsThird)
	scribble(reflect.ValueOf(&out3).Elem(), 0)
	if after := mustJSON(t, s3); !bytes.Equal(after, s3Before) {
		t.Errorf("%s: a value returned by Apply aliases its input state (README rule 4): %s", in.Event.Kind, firstDiff(s3Before, after))
	}
	if after := mustJSON(t, in3); !bytes.Equal(after, in3Before) {
		t.Errorf("%s: a value returned by Apply aliases its input (README rule 4): %s", in.Event.Kind, firstDiff(in3Before, after))
	}
	if err != nil {
		if !reflect.DeepEqual(out, task.Output{}) {
			t.Errorf("%s: an error must come with exactly task.Output{} (README rule 4)", in.Event.Kind)
		}
		return out, err
	}
	o := oracle{t: t, before: cloneState(t, s), in: in, out: out, env: env, issued: ids.issued[mark:]}
	o.check()
	if t.Failed() {
		t.Logf("history:\n%s\n  now: %s", strings.Join(log, "\n"), describe(in, out))
	}
	return out, nil
}

type oracle struct {
	t      *testing.T
	before task.State
	in     task.Input
	out    task.Output
	env    task.Env
	issued []contract.UUID
}

func (o *oracle) errorf(format string, args ...any) {
	o.t.Helper()
	o.t.Errorf("%s: %s", o.in.Event.Kind, fmt.Sprintf(format, args...))
}

var derivedPayloadKey = map[contract.EventKind]string{
	contract.EventKindTaskStateChanged: "task_state_changed", contract.EventKindStageRunCreated: "stage_run_created",
	contract.EventKindGateOpened: "gate_opened", contract.EventKindGateClosed: "gate_closed",
	contract.EventKindEventRejected: "event_rejected",
}

var derivedPayloadIs = map[contract.EventKind]func(any) bool{
	contract.EventKindTaskStateChanged: func(p any) bool { _, ok := p.(contract.EventPayloadTaskStateChanged); return ok },
	contract.EventKindStageRunCreated:  func(p any) bool { _, ok := p.(contract.EventPayloadStageRunCreated); return ok },
	contract.EventKindGateOpened:       func(p any) bool { _, ok := p.(contract.EventPayloadGateOpened); return ok },
	contract.EventKindGateClosed:       func(p any) bool { _, ok := p.(contract.EventPayloadGateClosed); return ok },
	contract.EventKindEventRejected:    func(p any) bool { _, ok := p.(contract.EventPayloadEventRejected); return ok },
}

func payloadMatches(kind contract.EventKind, p any) bool {
	is, ok := derivedPayloadIs[kind]
	return ok && is(p)
}

func isTerminalRun(s contract.StageRunState) bool {
	return s == contract.StageRunStateSucceeded || s == contract.StageRunStateFailed || s == contract.StageRunStateStopped
}

func isTerminalTask(s contract.TaskState) bool {
	return s == contract.TaskStateDone || s == contract.TaskStateCancelled
}

// allowedRunEdges is the stage-run lifecycle: the state a run may move to by one input.
var allowedRunEdges = map[contract.StageRunState][]contract.StageRunState{
	contract.StageRunStateWaiting:  {contract.StageRunStateStarting, contract.StageRunStateStopped},
	contract.StageRunStateStarting: {contract.StageRunStateRunning, contract.StageRunStateStopping, contract.StageRunStateSucceeded, contract.StageRunStateFailed},
	contract.StageRunStateRunning:  {contract.StageRunStateStopping, contract.StageRunStateSucceeded, contract.StageRunStateFailed},
	contract.StageRunStateStopping: {contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped},
}

func (o *oracle) check() {
	o.t.Helper()
	if rej := rejection(o.out); rej != nil {
		o.checkRejection(rej)
		return
	}
	o.checkEnvelopes()
	o.checkIDs()
	o.checkTask()
	o.checkRuns()
	o.checkGates()
	o.checkCommands()
	o.checkCancelWins()
	o.checkLeases()
	o.checkCloseRun()
}

func (o *oracle) checkRejection(rej *contract.EventPayloadEventRejected) {
	o.t.Helper()
	if len(o.out.Derived) != 1 || len(o.out.Commands) != 0 || o.out.CloseRun != nil {
		o.errorf("a rejection must be exactly one event.rejected, no command, no CloseRun (got %d derived, %d commands)",
			len(o.out.Derived), len(o.out.Commands))
	}
	if !bytes.Equal(mustJSON(o.t, o.out.State), mustJSON(o.t, o.before)) {
		o.errorf("a rejection changed the state")
	}
	if rej.RejectedKind != string(o.in.Event.Kind) {
		o.errorf("event.rejected.rejected_kind = %q, want %q", rej.RejectedKind, o.in.Event.Kind)
	}
	o.checkEnvelopes()
	o.checkIDs()
}

func (o *oracle) taskID() contract.UUID {
	if o.out.State.Task != nil {
		return o.out.State.Task.Record.ID
	}
	if o.in.Event.TaskID != nil {
		return *o.in.Event.TaskID
	}
	return ""
}

func (o *oracle) checkEnvelopes() {
	o.t.Helper()
	for _, d := range o.out.Derived {
		e := d.Event
		key, derived := derivedPayloadKey[e.Kind]
		if !derived {
			o.errorf("derived event of kind %s, which is not a derived kind (event.v1 x-faro-origin)", e.Kind)
			continue
		}
		if !payloadMatches(e.Kind, d.Payload) {
			o.errorf("derived %s carries a %T payload", e.Kind, d.Payload)
			continue
		}
		if err := validate("faro/event.v1#/$defs/payload/"+key, d.Payload); err != nil {
			o.errorf("derived %s payload is not schema-valid: %v", e.Kind, err)
		}
		wantTS := canonicalTimestamp(o.t, o.in.Event.Ts)
		if e.Ts != wantTS || e.Seq != 0 || e.TaskID == nil || *e.TaskID != o.taskID() {
			o.errorf("derived %s envelope: ts %s seq %d task %v; want canonical ts %s, seq 0, the task", e.Kind, e.Ts, e.Seq, e.TaskID, wantTS)
		}
		if e.CausationID == nil || *e.CausationID != o.in.Event.ID || e.CausationKind == nil ||
			*e.CausationKind != contract.EventRecordCausationKindEvent || e.CausationAttempt != nil {
			o.errorf("derived %s must be caused by the input event (causation_kind event, no attempt)", e.Kind)
		}
		if e.Actor.Kind != contract.ActorKindSystem {
			o.errorf("derived %s actor %s, want system", e.Kind, e.Actor.Kind)
		}
	}
}

func (o *oracle) checkIDs() {
	o.t.Helper()
	seen := map[contract.UUID]bool{}
	use := func(what string, id contract.UUID) {
		if !slices.Contains(o.issued, id) {
			o.errorf("%s id %s was not taken from the IDSource in this Apply", what, id)
		}
		if seen[id] {
			o.errorf("%s id %s is used twice", what, id)
		}
		seen[id] = true
	}
	for _, d := range o.out.Derived {
		use("derived "+string(d.Event.Kind), d.Event.ID)
	}
	for _, c := range o.out.Commands {
		use("command "+string(c.Record.Kind), c.Record.ID)
	}
	for _, r := range o.out.State.Runs[min(len(o.before.Runs), len(o.out.State.Runs)):] {
		use("new run", r.Record.ID)
	}
	for _, g := range o.out.State.Gates[min(len(o.before.Gates), len(o.out.State.Gates)):] {
		use("new gate", g.ID)
	}
}

func (o *oracle) stateChanges() []contract.EventPayloadTaskStateChanged {
	return derivedOf[contract.EventPayloadTaskStateChanged](o.out)
}

func (o *oracle) checkTask() {
	o.t.Helper()
	b, a := o.before.Task, o.out.State.Task
	changes := o.stateChanges()
	switch {
	case b == nil && a == nil:
		o.errorf("accepted, but there is still no task")
		return
	case b == nil:
		if o.in.Event.Kind != contract.EventKindTaskSubmitted {
			o.errorf("only task.submitted may create the task")
		}
		if len(changes) != 1 || changes[0].From != nil || changes[0].To != a.Record.State {
			o.errorf("task creation must derive one task.state_changed {from null, to %s}", a.Record.State)
		}
		return
	case a == nil:
		o.errorf("the task disappeared")
		return
	}
	if a.Record.ID != b.Record.ID || a.Record.Seq != b.Record.Seq {
		o.errorf("task identity changed")
	}
	if isTerminalTask(b.Record.State) && !bytes.Equal(withoutHousekeeping(o.t, *a), withoutHousekeeping(o.t, *b)) {
		o.errorf("terminal task %s changed beyond its labels and archived_at (terminal is absorbing)", b.Record.State)
	}
	if !slices.Equal(a.Record.Labels, b.Record.Labels) && o.in.Event.Kind != contract.EventKindTaskLabelled {
		o.errorf("%s changed the labels; only task.labelled does", o.in.Event.Kind)
	}
	if (a.Record.ArchivedAt == nil) != (b.Record.ArchivedAt == nil) ||
		(a.Record.ArchivedAt != nil && *a.Record.ArchivedAt != *b.Record.ArchivedAt) {
		if o.in.Event.Kind != contract.EventKindTaskArchived || b.Record.ArchivedAt != nil || !isTerminalTask(a.Record.State) {
			o.errorf("%s changed archived_at; only task.archived sets it, once, on a closed task", o.in.Event.Kind)
		}
	}
	if a.Record.State != b.Record.State {
		if len(changes) != 1 || changes[0].From == nil || *changes[0].From != b.Record.State || changes[0].To != a.Record.State {
			o.errorf("task %s → %s must derive exactly one task.state_changed with that from/to, got %v", b.Record.State, a.Record.State, changes)
		}
		if isTerminalTask(a.Record.State) && (changes[0].Outcome == nil || a.Record.Outcome == nil || a.Record.ClosedAt == nil) {
			o.errorf("a terminal task needs an outcome and closed_at (db.md CHECKs)")
		}
	} else if len(changes) != 0 {
		o.errorf("task.state_changed without a state change")
	}
	if a.Record.PendingIntent != nil { // rule 3: a consumed intent is cleared, so no terminal task keeps one
		cur := currentRun(o.out.State)
		if a.Record.State != contract.TaskStateRunning || cur == nil || graph.Interruptible(cur.Record.Kind) ||
			(cur.Record.State != contract.StageRunStateRunning && cur.Record.State != contract.StageRunStateStopping) {
			o.errorf("pending_intent is only for a non-interruptible running or stopping current run (ADR-0002 §3)")
		}
	}
}

// currentRun is the task's non-terminal run, if any.
func currentRun(s task.State) *task.Run {
	for i := range s.Runs {
		if !isTerminalRun(s.Runs[i].Record.State) {
			return &s.Runs[i]
		}
	}
	return nil
}

// withoutHousekeeping drops the fields a closed task may still change: labels (task-lifecycle "Labels and priority
// edits", any state) and archived_at ("Archive").
func withoutHousekeeping(t *testing.T, tk task.Task) []byte {
	tk.Record.Labels, tk.Record.ArchivedAt = nil, nil
	return mustJSON(t, tk)
}

func withoutLease(t *testing.T, r task.Run) []byte {
	r.Record.Capacity, r.CapacityGen = nil, 0
	return mustJSON(t, r)
}

func (o *oracle) checkRuns() {
	o.t.Helper()
	b, a := o.before.Runs, o.out.State.Runs
	if len(a) < len(b) {
		o.errorf("runs were removed")
		return
	}
	for i := range b {
		br, ar := b[i].Record, a[i].Record
		if br.ID != ar.ID || br.Stage != ar.Stage || br.Kind != ar.Kind || br.Attempt != ar.Attempt || br.TaskID != ar.TaskID {
			o.errorf("run %d changed identity or order", i)
			continue
		}
		if isTerminalRun(br.State) && !bytes.Equal(withoutLease(o.t, b[i]), withoutLease(o.t, a[i])) {
			o.errorf("terminal run %s#%d changed beyond its lease view (terminal is absorbing)", br.Stage, br.Attempt)
		}
		if br.State != ar.State && !slices.Contains(allowedRunEdges[br.State], ar.State) {
			settledRider := o.in.Event.Kind == contract.EventKindStageRunBatched &&
				br.State == contract.StageRunStateWaiting && ar.State == contract.StageRunStateSucceeded
			if !settledRider {
				o.errorf("run %s#%d moved %s → %s (ADR 0001)", br.Stage, br.Attempt, br.State, ar.State)
			}
		}
	}
	created := derivedOf[contract.EventPayloadStageRunCreated](o.out)
	if len(created) != len(a)-len(b) {
		o.errorf("%d stage_run.created for %d new runs", len(created), len(a)-len(b))
	}
	for _, d := range o.out.Derived {
		p, ok := d.Payload.(contract.EventPayloadStageRunCreated)
		if !ok {
			continue
		}
		var nr *contract.StageRunRecord
		for i := len(b); i < len(a); i++ {
			if d.Event.StageRunID != nil && a[i].Record.ID == *d.Event.StageRunID {
				nr = &a[i].Record
			}
		}
		if nr == nil {
			o.errorf("stage_run.created names no new run (envelope stage_run_id must be the new run)")
			continue
		}
		if nr.State != contract.StageRunStateWaiting || nr.Stage != p.Stage || nr.Kind != p.Kind || nr.Attempt != p.Attempt ||
			!sameTS(nr.RetryAfter, p.RetryAfter) || !sameID(nr.ResumedFrom, p.ResumedFrom) {
			o.errorf("new run %s#%d does not match its stage_run.created (waiting, stage, kind, attempt, retry_after, resumed_from)", nr.Stage, nr.Attempt)
		}
		if st, ok := o.env.Graph.Stage(p.Stage); !ok || st.Kind != p.Kind {
			o.errorf("stage_run.created for stage %s of kind %s, not in the declaration", p.Stage, p.Kind)
		}
	}
	active := 0
	attempts := map[contract.Key]int{}
	for i, r := range a {
		rec := r.Record
		if !isTerminalRun(rec.State) {
			active++
			if i != len(a)-1 {
				o.errorf("non-terminal run %s#%d is not the newest run", rec.Stage, rec.Attempt)
			}
		}
		attempts[rec.Stage]++
		if rec.Attempt != attempts[rec.Stage] {
			o.errorf("run %s has attempt %d, want %d (attempts of a stage are 1..n in creation order)", rec.Stage, rec.Attempt, attempts[rec.Stage])
		}
		o.checkRunFields(rec)
		if err := validate("faro/stage-run.v1", rec); err != nil {
			o.errorf("run %s#%d is not a valid stage-run.v1 record: %v", rec.Stage, rec.Attempt, err)
		}
	}
	if o.out.State.Task != nil {
		running := o.out.State.Task.Record.State == contract.TaskStateRunning
		if running && active != 1 || !running && active != 0 {
			o.errorf("task %s with %d non-terminal runs (running ⇔ exactly one current run, G-5)", o.out.State.Task.Record.State, active)
		}
	}
}

func (o *oracle) checkRunFields(r contract.StageRunRecord) {
	o.t.Helper()
	terminal := isTerminalRun(r.State)
	if terminal != (r.EndedAt != nil) {
		o.errorf("run %s#%d %s: terminal ⇔ ended_at", r.Stage, r.Attempt, r.State)
	}
	if (r.State == contract.StageRunStateFailed) != (r.FailureClass != nil) {
		o.errorf("run %s#%d %s: failed ⇔ failure_class", r.Stage, r.Attempt, r.State)
	}
	if r.State == contract.StageRunStateStopped && (r.StopCause == nil || *r.StopCause == contract.StopCauseCapacityLost) {
		o.errorf("run %s#%d stopped without stop_cause cancel, halted or not_placed", r.Stage, r.Attempt)
	}
	if r.State == contract.StageRunStateStopping && r.StopCause == nil {
		o.errorf("run %s#%d stopping without a stop_cause", r.Stage, r.Attempt)
	}
	if (r.State == contract.StageRunStateSucceeded) != (r.Result != nil && r.RoutingKey != nil) {
		o.errorf("run %s#%d %s: succeeded ⇔ result and routing_key", r.Stage, r.Attempt, r.State)
	}
	if r.Result != nil {
		if r.ResultSchema == nil {
			o.errorf("run %s#%d stored a result without its schema", r.Stage, r.Attempt)
		} else if *r.ResultSchema == contract.OutputContractFaroDeliveryV2 {
			if err := validate(string(*r.ResultSchema), *r.Result); err != nil {
				o.errorf("run %s#%d: stored result violates %s: %v", r.Stage, r.Attempt, *r.ResultSchema, err)
			}
		} else if status, _ := (*r.Result)["status"].(string); r.RoutingKey == nil || status != string(*r.RoutingKey) {
			// An agent's body was validated once, by the worker; core keeps it under a fitting envelope.
			o.errorf("run %s#%d: stored agent result's status %q is not its routing key", r.Stage, r.Attempt, status)
		}
	}
	numbers := make(map[int]bool, len(r.Invocations))
	for _, inv := range r.Invocations {
		if numbers[inv.N] {
			o.errorf("run %s#%d has duplicate invocation number %d", r.Stage, r.Attempt, inv.N)
		}
		numbers[inv.N] = true
	}
	if r.Transcript != nil && !persistableTranscript(r.Transcript) {
		o.errorf("run %s#%d has an unpersistable transcript", r.Stage, r.Attempt)
	}
}

func persistableTranscript(transcript *contract.TranscriptRef) bool {
	return strings.HasPrefix(string(transcript.Path), "/") &&
		transcript.Bytes >= 0 && transcript.OffsetStart >= 0 && transcript.OffsetEnd >= transcript.OffsetStart
}

func sameTS(a, b *contract.Timestamp) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return tsEqual(*a, *b)
}

func tsEqual(a, b contract.Timestamp) bool {
	ta, ea := parseAny(a)
	tb, eb := parseAny(b)
	return ea == nil && eb == nil && ta.Equal(tb)
}

func sameID(a, b *contract.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (o *oracle) checkGates() {
	o.t.Helper()
	b, a := o.before.Gates, o.out.State.Gates
	if len(a) < len(b) {
		o.errorf("gates were removed")
		return
	}
	open := 0
	for i, g := range a {
		if g.State == contract.GateStateOpen {
			open++
		}
		if err := validate("faro/gate.v1", g); err != nil {
			o.errorf("gate %d is not a valid gate.v1 record: %v", i, err)
		}
		if strings.ContainsRune(g.Question, 0) {
			o.errorf("gate %d contains NUL in its question", i)
		}
		if i < len(b) && b[i].State != contract.GateStateOpen && !bytes.Equal(mustJSON(o.t, b[i]), mustJSON(o.t, g)) {
			o.errorf("a closed gate changed")
		}
		if i < len(b) && b[i].ID != g.ID {
			o.errorf("gate identity or order changed")
		}
	}
	if open > 1 {
		o.errorf("%d open gates (one open gate per task)", open)
	}
	if o.out.State.Task != nil && (o.out.State.Task.Record.State == contract.TaskStateBlocked) != (open == 1) {
		o.errorf("task %s with %d open gates (blocked ⇔ one open gate)", o.out.State.Task.Record.State, open)
	}
	opened := derivedOf[contract.EventPayloadGateOpened](o.out)
	if len(opened) != len(a)-len(b) {
		o.errorf("%d gate.opened for %d new gates", len(opened), len(a)-len(b))
	}
	for _, p := range opened {
		var g *contract.GateRecord
		for i := len(b); i < len(a); i++ {
			if a[i].ID == p.GateID {
				g = &a[i]
			}
		}
		if g == nil {
			o.errorf("gate.opened %s names no new gate", p.GateID)
			continue
		}
		if g.State != contract.GateStateOpen || g.Kind != p.Kind || g.DefaultOption != p.DefaultOption ||
			!sameTS(g.Deadline, p.Deadline) || !bytes.Equal(mustJSON(o.t, g.Options), mustJSON(o.t, p.Options)) ||
			g.TaskID != o.taskID() || !tsEqual(g.OpenedAt, o.in.Event.Ts) {
			o.errorf("new gate does not match its gate.opened (open, kind, options, default, deadline, task, opened_at)")
		}
	}
	closed := derivedOf[contract.EventPayloadGateClosed](o.out)
	nClosed := 0
	for i := range b {
		if b[i].State == contract.GateStateOpen && a[i].State != contract.GateStateOpen {
			nClosed++
			var p *contract.EventPayloadGateClosed
			for j := range closed {
				if closed[j].GateID == a[i].ID {
					p = &closed[j]
				}
			}
			if p == nil || string(p.State) != string(a[i].State) || a[i].ClosedAt == nil {
				o.errorf("gate %s closed as %s without a matching gate.closed and closed_at", a[i].ID, a[i].State)
			}
		}
	}
	if nClosed != len(closed) {
		o.errorf("%d gate.closed for %d closed gates", len(closed), nClosed)
	}
}

func (o *oracle) runBefore(id contract.UUID) *task.Run {
	for i := range o.before.Runs {
		if o.before.Runs[i].Record.ID == id {
			return &o.before.Runs[i]
		}
	}
	return nil
}

func (o *oracle) runAfter(id contract.UUID) *task.Run {
	for i := range o.out.State.Runs {
		if o.out.State.Runs[i].Record.ID == id {
			return &o.out.State.Runs[i]
		}
	}
	return nil
}

func (o *oracle) checkCommands() {
	o.t.Helper()
	stops, starts := map[contract.UUID]int{}, map[contract.UUID]int{}
	for _, c := range o.out.Commands {
		r := c.Record
		if r.StageRunID == nil || o.runAfter(*r.StageRunID) == nil {
			o.errorf("command %s names no run of the task", r.Kind)
			continue
		}
		if r.TaskID == nil || *r.TaskID != o.taskID() || r.CausedByEvent != o.in.Event.ID || r.NotBefore != nil ||
			!tsEqual(r.CreatedAt, o.in.Event.Ts) || r.Seq != 0 {
			o.errorf("command %s envelope: want the task, caused_by_event = input, created_at = ts, no not_before, seq 0", r.Kind)
		}
		run := o.runAfter(*r.StageRunID).Record
		switch r.Kind {
		case contract.CommandKindStopJob:
			stops[run.ID]++
			p, ok := c.Payload.(contract.CommandPayloadStopJob)
			if !ok {
				o.errorf("stop_job carries a %T payload", c.Payload)
				continue
			}
			if err := validate("faro/command.v1#/$defs/payload/stop_job", p); err != nil {
				o.errorf("stop_job payload is not schema-valid: %v", err)
			}
			if p.StageRunID != run.ID || run.StopCause == nil || p.Cause != *run.StopCause || p.GraceS != o.env.Config.Limits.StopGraceS {
				o.errorf("stop_job {%s, %s, grace %d}: want the run, its stop_cause, grace_s = limits.stop_grace_s", p.StageRunID, p.Cause, p.GraceS)
			}
		case contract.CommandKindStartJob:
			starts[run.ID]++
			p, ok := c.Payload.(contract.CommandPayloadStartJob)
			if !ok {
				o.errorf("start_job carries a %T payload", c.Payload)
				continue
			}
			j := p.Job
			if j.Schema != "faro.job.v1" || j.StageRunID != run.ID || j.TaskID != run.TaskID || j.Stage != run.Stage ||
				j.Kind != run.Kind || j.Attempt != run.Attempt || j.Interruptible != graph.Interruptible(run.Kind) ||
				!sameSeq(j.FencingToken, run.RepoLeaseFencingToken) {
				o.errorf("start_job job identity (schema, run, task, stage, kind, attempt, interruptible, fencing_token) does not match the run")
			}
			var extendS *int
			if j.Spec.Agent != nil {
				extendS = j.Spec.Agent.Inputs.ExtendBudgetS
			}
			o.checkJobTimeouts(j, extendS)
		case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
			o.errorf("core/task emitted %s", r.Kind)
		}
	}
	for _, ar := range o.out.State.Runs {
		br := o.runBefore(ar.Record.ID)
		wantStop, wantStart := 0, 0
		if br != nil && ar.Record.State == contract.StageRunStateStopping &&
			(br.Record.State == contract.StageRunStateStarting || br.Record.State == contract.StageRunStateRunning) {
			wantStop = 1
		}
		if br != nil && br.Record.State == contract.StageRunStateWaiting && ar.Record.State == contract.StageRunStateStarting {
			wantStart = 1
		}
		if stops[ar.Record.ID] != wantStop || starts[ar.Record.ID] != wantStart {
			o.errorf("run %s#%d: %d stop_job and %d start_job; want %d and %d (stop_job ⇔ entered stopping from starting/running; start_job ⇔ admitted)",
				ar.Record.Stage, ar.Record.Attempt, stops[ar.Record.ID], starts[ar.Record.ID], wantStop, wantStart)
		}
	}
}

// checkJobTimeouts is README rule 1 for the part of the job step 3 builds: job.v1 timeouts are the config limits,
// each within the schema's 1..2^63-1. The wall budget is the task tier's for a run that takes agent turns; a run that
// executes the repo's check (check, integrate) holds for what that check costs, the repo's and not the tier's (task
// 7548), so here it is only schema-bounded and the step-10 suite pins it against a repo's check timeout. A run an
// extend_budget answer resumes (its inputs carry extend_budget_s) has the tier's budget plus the extension (task 68561).
// An agent's run carries a bound on its wait for capacity when the config sets one (task 105467), and a check placed on
// the host one of 0: its broker grants it at once or declines it, so it never waits there (task 124767). An admission
// without a placement is one an earlier version recorded, and its bound is not pinned.
func (o *oracle) checkJobTimeouts(j contract.Job, extendS *int) {
	o.t.Helper()
	kind, got := j.Kind, j.Timeouts
	l := o.env.Config.Limits
	wall := map[contract.Tier]int{contract.TierS: l.WallBudgetS.S, contract.TierM: l.WallBudgetS.M, contract.TierL: l.WallBudgetS.L}
	want := contract.JobTimeouts{WallS: wall[o.out.State.Task.Record.Spec.Tier], StallS: l.StallS, ExitGraceS: l.ExitGraceS,
		StopGraceS: l.StopGraceS, ResumeMinS: l.ResumeMinS}
	if extendS != nil {
		want.WallS += *extendS
	}
	if kind == contract.StageKindCheck || kind == contract.StageKindIntegrate {
		want.WallS = got.WallS
	}
	if kind == contract.StageKindExecute && l.GrantWaitS > 0 {
		want.GrantWaitS = &l.GrantWaitS
	}
	if kind == contract.StageKindCheck {
		switch {
		case j.Placement == nil:
			want.GrantWaitS = got.GrantWaitS
		case *j.Placement == "host":
			want.GrantWaitS = ptr(0)
		}
	}
	if !reflect.DeepEqual(got, want) || got.WallS < 1 || got.StallS < 1 || got.ExitGraceS < 1 || got.StopGraceS < 1 || got.ResumeMinS < 1 {
		o.errorf("%s start_job timeouts %s; want %s from config.limits, each >= 1 (job.v1)", kind, mustJSON(o.t, got), mustJSON(o.t, want))
	}
}

func sameSeq(a, b *contract.Seq) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// checkCancelWins is V-11: an accepted stage_run.ended of a run with a recorded cancel cancels the task and derives
// no successor, retry or gate.
func (o *oracle) checkCancelWins() {
	o.t.Helper()
	if o.in.Event.Kind != contract.EventKindStageRunEnded || o.in.Event.StageRunID == nil || o.before.Task == nil {
		return
	}
	br := o.runBefore(*o.in.Event.StageRunID)
	if br == nil {
		return
	}
	recorded := br.Record.StopCause != nil && *br.Record.StopCause == contract.StopCauseCancel ||
		o.before.Task.Record.PendingIntent != nil && *o.before.Task.Record.PendingIntent == contract.PendingIntentCancel
	if !recorded {
		return
	}
	if o.out.State.Task.Record.State != contract.TaskStateCancelled {
		o.errorf("a recorded cancel must win at ended: task is %s, want cancelled (V-11)", o.out.State.Task.Record.State)
	}
	if len(derivedOf[contract.EventPayloadStageRunCreated](o.out)) > 0 || len(derivedOf[contract.EventPayloadGateOpened](o.out)) > 0 {
		o.errorf("a recorded cancel must derive no successor, retry or gate (V-11)")
	}
}

// checkLeases is the settle rule computed from the before-state and the input (rule 5 of the step-3 reference; R-9). For an
// accepted capacity_observed the expected stored view and generation are derived here and compared whole, and so is the
// lease-loss stop (rule 3). Every other run, and every run under any other input, keeps its view and generation.
func (o *oracle) checkLeases() {
	o.t.Helper()
	p, observed := o.in.Payload.(contract.EventPayloadStageRunCapacityObserved)
	for _, br := range o.before.Runs {
		ar := o.runAfter(br.Record.ID)
		if ar == nil {
			continue
		}
		target := observed && o.in.Event.StageRunID != nil && *o.in.Event.StageRunID == br.Record.ID
		wantLease, wantGen := br.Record.Capacity, br.CapacityGen
		wantState, wantCause := br.Record.State, br.Record.StopCause
		if target && settles(br, p) {
			wantLease, wantGen = &p.Capacity, p.Generation
			if leaseLost(br.Record.State, p.Capacity) {
				wantState, wantCause = contract.StageRunStateStopping, ptr(lossCause(br.Record, p.Capacity))
			}
		}
		if !jsonEqual(o.t, ar.Record.Capacity, wantLease) || ar.CapacityGen != wantGen {
			o.errorf("run %s#%d stored lease %s gen %d; the settle rule gives %s gen %d", br.Record.Stage, br.Record.Attempt,
				mustJSON(o.t, ar.Record.Capacity), ar.CapacityGen, mustJSON(o.t, wantLease), wantGen)
		}
		if !target {
			continue
		}
		if ar.Record.State != wantState || !sameCause(ar.Record.StopCause, wantCause) {
			o.errorf("run %s#%d after capacity_observed is %s (%v); the lease-loss rule gives %s (%v)", br.Record.Stage,
				br.Record.Attempt, ar.Record.State, ar.Record.StopCause, wantState, wantCause)
		}
		b, a := br, *ar
		b.Record.State, b.Record.StopCause, a.Record.State, a.Record.StopCause = "", nil, "", nil
		if !bytes.Equal(withoutLease(o.t, b), withoutLease(o.t, a)) {
			o.errorf("capacity_observed changed run %s#%d beyond its view and the lease-loss stop", br.Record.Stage, br.Record.Attempt)
		}
	}
	if observed && o.before.Task != nil && o.out.State.Task != nil {
		bt, at := *o.before.Task, *o.out.State.Task
		bt.Record.UpdatedAt, at.Record.UpdatedAt = "", ""
		if !jsonEqual(o.t, at, bt) {
			o.errorf("capacity_observed changed the task (beyond updated_at)")
		}
	}
}

// settles is the settle rule: store iff there is no view or (history_gen, rev) is higher, unless the run is terminal
// and its stored view is terminal.
func settles(r task.Run, p contract.EventPayloadStageRunCapacityObserved) bool {
	l := r.Record.Capacity
	if l == nil {
		return true
	}
	if isTerminalRun(r.Record.State) && l.Settled {
		return false
	}
	return p.Generation > r.CapacityGen || p.Generation == r.CapacityGen && p.Capacity.Version > l.Version
}

// lossCause is why a loss stops its run: not_placed for a starting check whose reservation ended on its wait timeout
// without ever holding capacity (the broker declined to grant it at once), capacity_lost for any other.
func lossCause(r contract.StageRunRecord, v contract.BrokerObservation) contract.StopCause {
	held := r.Capacity != nil && r.Capacity.Status == contract.BrokerStatusHeld
	if r.Kind == contract.StageKindCheck && r.State == contract.StageRunStateStarting && !held &&
		v.Reason != nil && *v.Reason == contract.BrokerReasonTimeout {
		return contract.StopCauseNotPlaced
	}
	return contract.StopCauseCapacityLost
}

// A loss stops active work unless it is the expected result of Faro's release.
func leaseLost(state contract.StageRunState, v contract.BrokerObservation) bool {
	active := state == contract.StageRunStateStarting || state == contract.StageRunStateRunning
	return active && v.Status == "lost" && (v.Reason == nil || *v.Reason != "released")
}

// scribble overwrites every value reachable from v (strings, numbers, booleans, map entries, slice elements, pointer
// targets, interface contents), so any memory the output shares with an input shows up as a changed input.
func scribble(v reflect.Value, depth int) {
	if depth > 40 || !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			scribble(v.Elem(), depth+1)
		}
	case reflect.Interface:
		if !v.IsNil() {
			e := v.Elem()
			c := reflect.New(e.Type()).Elem()
			c.Set(e)
			scribble(c, depth+1)
			if v.CanSet() {
				v.Set(c)
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Field(i); f.CanSet() {
				scribble(f, depth+1)
			}
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			scribble(v.Index(i), depth+1)
		}
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			scribble(v.Index(i), depth+1)
		}
	case reflect.Map:
		scribbleMap(v, depth)
	case reflect.String:
		if v.CanSet() && v.Type().Name() == "Decimal" { // keep a valid number literal, so JSON still encodes
			v.SetString("71")
		} else if v.CanSet() {
			v.SetString(v.String() + "~")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.CanSet() {
			v.SetInt(v.Int() ^ 1)
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if v.CanSet() {
			v.SetUint(v.Uint() ^ 1)
		}
	case reflect.Bool:
		if v.CanSet() {
			v.SetBool(!v.Bool())
		}
	case reflect.Float32, reflect.Float64:
		if v.CanSet() {
			v.SetFloat(v.Float() + 1)
		}
	case reflect.Invalid, reflect.Complex64, reflect.Complex128, reflect.Chan, reflect.Func, reflect.UnsafePointer:
	}
}

// deepCopy copies a value with no shared pointers, maps, slices or interface contents.
func deepCopy[T any](v T) T {
	var out T
	copyValue(reflect.ValueOf(&out).Elem(), reflect.ValueOf(&v).Elem())
	return out
}

func copyValue(dst, src reflect.Value) {
	switch src.Kind() {
	case reflect.Pointer:
		if !src.IsNil() {
			p := reflect.New(src.Type().Elem())
			copyValue(p.Elem(), src.Elem())
			dst.Set(p)
		}
	case reflect.Interface:
		if !src.IsNil() {
			c := reflect.New(src.Elem().Type()).Elem()
			copyValue(c, src.Elem())
			dst.Set(c)
		}
	case reflect.Struct:
		for i := 0; i < src.NumField(); i++ {
			if dst.Field(i).CanSet() {
				copyValue(dst.Field(i), src.Field(i))
			}
		}
	case reflect.Slice:
		if !src.IsNil() {
			s := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
			for i := 0; i < src.Len(); i++ {
				copyValue(s.Index(i), src.Index(i))
			}
			dst.Set(s)
		}
	case reflect.Map:
		if !src.IsNil() {
			m := reflect.MakeMapWithSize(src.Type(), src.Len())
			for _, k := range src.MapKeys() {
				c := reflect.New(src.Type().Elem()).Elem()
				copyValue(c, src.MapIndex(k))
				m.SetMapIndex(k, c)
			}
			dst.Set(m)
		}
	case reflect.Array:
		for i := 0; i < src.Len(); i++ {
			copyValue(dst.Index(i), src.Index(i))
		}
	case reflect.Invalid, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32,
		reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.Chan, reflect.Func, reflect.String,
		reflect.UnsafePointer:
		dst.Set(src)
	}
}

// firstDiff shows where two JSON encodings start to differ.
func firstDiff(a, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	lo := max(i-80, 0)
	return fmt.Sprintf("…%s… became …%s…", a[lo:min(i+40, len(a))], b[lo:min(i+40, len(b))])
}

func scribbleMap(v reflect.Value, depth int) {
	if v.IsNil() {
		return
	}
	for _, k := range v.MapKeys() {
		c := reflect.New(v.Type().Elem()).Elem()
		c.Set(v.MapIndex(k))
		scribble(c, depth+1)
		v.SetMapIndex(k, c)
	}
	if v.Type().Key().Kind() == reflect.String {
		v.SetMapIndex(reflect.ValueOf("zz_scribble").Convert(v.Type().Key()), reflect.Zero(v.Type().Elem()))
	}
}

func (o *oracle) checkCloseRun() {
	o.t.Helper()
	ended := o.in.Event.Kind == contract.EventKindStageRunEnded
	if !ended {
		if o.out.CloseRun != nil {
			o.errorf("CloseRun set by an input other than stage_run.ended")
		}
		return
	}
	c := o.out.CloseRun
	if c == nil || o.in.Event.StageRunID == nil || c.StageRunID != *o.in.Event.StageRunID {
		o.errorf("an accepted stage_run.ended must close its run's commands (CloseRun, G-1)")
		return
	}
	var want *contract.UUID
	if o.in.Event.CausationKind != nil && *o.in.Event.CausationKind == contract.EventRecordCausationKindCommand {
		want = o.in.Event.CausationID
	}
	if !sameID(c.ReportingCommandID, want) {
		o.errorf("CloseRun.ReportingCommandID = %v, want the reporting command %v", c.ReportingCommandID, want)
	}
	p := o.in.Payload.(contract.EventPayloadStageRunEnded)
	r := o.runAfter(c.StageRunID)
	if r == nil {
		return
	}
	o.checkTerminalInvocations(r.Record, p.Invocations)
	wantTranscript := p.Transcript
	if wantTranscript != nil && !persistableTranscript(wantTranscript) {
		wantTranscript = nil
	}
	if !jsonEqual(o.t, r.Record.Transcript, wantTranscript) {
		o.errorf("transcript for run %s = %+v, want %+v", c.StageRunID, r.Record.Transcript, wantTranscript)
	}
}

func (o *oracle) checkTerminalInvocations(run contract.StageRunRecord, reported []contract.Invocation) {
	o.t.Helper()
	const endedSchema = "faro/event.v1#/$defs/payload/stage_run_ended"
	byNumber := make(map[int][]contract.Invocation, len(reported))
	want := slices.Clone(reported)
	for i, inv := range reported {
		envelope := contract.EventPayloadStageRunEnded{
			State:       contract.TerminalStageRunStateStopped,
			Invocations: []contract.Invocation{inv},
		}
		if validate(endedSchema, envelope) == nil {
			inv = canonicalInvocation(o.t, inv)
			want[i] = inv
			byNumber[inv.N] = append(byNumber[inv.N], inv)
		}
	}
	if len(byNumber) == len(reported) {
		if !jsonEqual(o.t, run.Invocations, want) {
			o.errorf("invocations for run %s differ from the report: got %d rows, want %d with the reported fields and usage",
				run.ID, len(run.Invocations), len(reported))
		}
		return
	}
	for _, got := range run.Invocations {
		options := byNumber[got.N]
		if !slices.ContainsFunc(options, func(in contract.Invocation) bool { return jsonEqual(o.t, got, in) }) {
			o.errorf("invocation %d for run %s does not match any valid reported row", got.N, run.ID)
		}
		delete(byNumber, got.N)
	}
	// A duplicate makes that number ambiguous. Every other valid row is still required.
	for n, rows := range byNumber {
		if len(rows) == 1 {
			o.errorf("valid invocation %d and its usage were lost for run %s", n, run.ID)
		}
	}
}

// parseAny reads a UTC timestamp for comparisons that must not fail the test by themselves.
func parseAny(s contract.Timestamp) (time.Time, error) {
	if !strings.HasSuffix(string(s), "Z") {
		return time.Time{}, fmt.Errorf("%q is not UTC with Z", s)
	}
	return time.Parse(time.RFC3339Nano, string(s))
}

// jsonEqual compares two values by their JSON encoding.
func jsonEqual(t *testing.T, a, b any) bool { return bytes.Equal(mustJSON(t, a), mustJSON(t, b)) }

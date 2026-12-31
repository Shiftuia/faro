package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/notify"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/store"
)

var systemActor = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}

// outcome is what applying one input recorded.
type outcome struct {
	seq contract.Seq
	// rejected is the reason of the event.rejected that left state unchanged, or nil.
	rejected *contract.RejectReason
	// state is the task's state after an accepted task input, empty for any other input.
	state contract.TaskState
}

// appendInput appends the input event, assigning its writer seq and payload map,
// and returns the one derived-ID cursor of this input, typed as the port
// the cores declare so that they take it as it is.
func (w *writer) appendInput(ctx context.Context, ev *contract.EventRecord, payload any) (task.IDSource, error) {
	ev.Schema = "faro.event.v1"
	asMap, err := payloadMap(payload)
	if err != nil {
		return nil, err
	}
	ev.Payload = asMap
	seq, err := w.insertEvent(ctx, *ev, payload)
	if err != nil {
		return nil, err
	}
	ev.Seq = seq
	return NewDerivedIDs(ev.ID, ev.Ts)
}

func (w *writer) insertEvent(ctx context.Context, ev contract.EventRecord, payload any) (contract.Seq, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("engine: encode %s: %w", ev.Kind, err)
	}
	if err := appendable(ev, raw); err != nil {
		return 0, err
	}
	seq, err := w.q.InsertEvent(ctx, store.InsertEventParams{
		ID:               string(ev.ID),
		Ts:               string(ev.Ts),
		Kind:             string(ev.Kind),
		TaskID:           nullable(ev.TaskID),
		StageRunID:       nullable(ev.StageRunID),
		ActorKind:        string(ev.Actor.Kind),
		ActorID:          ev.Actor.ID,
		CausationID:      nullable(ev.CausationID),
		CausationKind:    nullable(ev.CausationKind),
		CausationAttempt: nullableInt(ev.CausationAttempt),
		IdempotencyKey:   nullable(ev.IdempotencyKey),
		PayloadJson:      string(raw),
	})
	if err != nil {
		return 0, fmt.Errorf("engine: append %s: %w", ev.Kind, err)
	}
	return contract.Seq(seq), nil
}

// appendable is the one conformance rule of the log: an event is appended only when the published contract
// (faro/event.v1, which the CLI decodes with) accepts it. The transaction fails and nothing is written, so a new
// kind or field without its schema fails where it is first emitted.
func appendable(ev contract.EventRecord, payload []byte) error {
	ev.Schema, ev.Seq = "faro.event.v1", 1 // the seq is the store's to assign; any valid one lets the envelope be read
	// Numbers stay as written: a float64 would turn a large integer into one the contract refuses.
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	if err := dec.Decode(&ev.Payload); err != nil {
		return fmt.Errorf("engine: append %s: payload is not an object: %w", ev.Kind, err)
	}
	record, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("engine: encode %s: %w", ev.Kind, err)
	}
	if _, err := decode.Decode("faro/event.v1", record); err != nil {
		return fmt.Errorf("engine: append %s: the event contract refuses it: %w", ev.Kind, err)
	}
	return nil
}

// appendDerived appends the derived events in order and returns their records.
func (w *writer) appendDerived(ctx context.Context, derived []task.Derived) ([]contract.EventRecord, error) {
	records := make([]contract.EventRecord, 0, len(derived))
	for _, d := range derived {
		record := d.Event
		asMap, err := payloadMap(d.Payload)
		if err != nil {
			return nil, err
		}
		record.Payload = asMap
		if record.Seq, err = w.insertEvent(ctx, record, d.Payload); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

// appendCommands queues the aggregate's commands, then the notifications of this input.
func (w *writer) appendCommands(
	ctx context.Context,
	in contract.EventRecord,
	derived []contract.EventRecord,
	commands []task.Command,
	ids task.IDSource,
	halt haltNotice,
) error {
	for _, c := range commands {
		if err := w.insertCommand(ctx, c.Record, c.Payload); err != nil {
			return err
		}
	}
	notifyOnEnd, err := w.taskNotifiesOnEnd(ctx, in.TaskID)
	if err != nil {
		return err
	}
	alertKind, err := w.alertKindOf(ctx, in)
	if err != nil {
		return err
	}
	routes := notify.Routes{
		Sinks: notify.Sinks(w.cfg.Notify), NotifyOnEnd: notifyOnEnd, HaltStarted: halt.started, HaltEnded: halt.ended,
		AlertKind: alertKind,
	}
	for _, c := range notify.For(in, derived, routes, ids.Next) {
		if err := w.insertCommand(ctx, c, c.Payload); err != nil {
			return err
		}
	}
	return nil
}

// taskNotifiesOnEnd reads the input's task's recorded notify_on_end, false
// when the input names no task.
func (w *writer) taskNotifiesOnEnd(ctx context.Context, taskID *contract.UUID) (bool, error) {
	if taskID == nil {
		return false, nil
	}
	notifies, err := w.q.TaskNotifyOnEnd(ctx, string(*taskID))
	if err != nil {
		return false, fmt.Errorf("engine: task %s notify_on_end: %w", *taskID, err)
	}
	return notifies, nil
}

func (w *writer) insertCommand(ctx context.Context, record contract.CommandRecord, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("engine: encode %s: %w", record.Kind, err)
	}
	err = w.q.InsertCommand(ctx, store.InsertCommandParams{
		ID:            string(record.ID),
		Kind:          string(record.Kind),
		TaskID:        nullable(record.TaskID),
		StageRunID:    nullable(record.StageRunID),
		CausedByEvent: string(record.CausedByEvent),
		PayloadJson:   string(raw),
		CreatedAt:     string(record.CreatedAt),
		NotBefore:     nullable(record.NotBefore),
	})
	if err != nil {
		return fmt.Errorf("engine: queue %s: %w", record.Kind, err)
	}
	return nil
}

// rejectInput records an input the writer refuses before any aggregate can own it:
// the input, keeping its key and causation, and its event.rejected.
func (w *writer) rejectInput(
	ctx context.Context,
	ev contract.EventRecord,
	payload any,
	reason contract.RejectReason,
) (outcome, error) {
	ids, err := w.appendInput(ctx, &ev, payload)
	if err != nil {
		return outcome{}, err
	}
	rejection := rejectionOf(ev, string(ev.Kind), reason, ids)
	if _, err := w.appendDerived(ctx, []task.Derived{rejection}); err != nil {
		return outcome{}, err
	}
	return outcome{seq: ev.Seq, rejected: &reason}, nil
}

func rejectionOf(in contract.EventRecord, kind string, reason contract.RejectReason, ids task.IDSource) task.Derived {
	causation := contract.EventRecordCausationKindEvent
	return task.Derived{
		Event: contract.EventRecord{
			Schema:        "faro.event.v1",
			ID:            ids.Next(),
			Ts:            in.Ts,
			Kind:          contract.EventKindEventRejected,
			TaskID:        in.TaskID,
			StageRunID:    in.StageRunID,
			Actor:         systemActor,
			CausationID:   &in.ID,
			CausationKind: &causation,
		},
		Payload: contract.EventPayloadEventRejected{RejectedKind: kind, ReasonCode: reason},
	}
}

func rejectedReason(derived []task.Derived) *contract.RejectReason {
	for _, d := range derived {
		if p, ok := d.Payload.(contract.EventPayloadEventRejected); ok {
			return &p.ReasonCode
		}
	}
	return nil
}

// applyTask appends a task-aggregate input and persists everything core/task decides.
func (w *writer) applyTask(ctx context.Context, ev contract.EventRecord, payload any, agg aggregate) (outcome, error) {
	ids, err := w.appendInput(ctx, &ev, payload)
	if err != nil {
		return outcome{}, err
	}
	in := task.Input{Event: ev, Payload: payload}
	env, err := w.taskEnv(ctx, agg)
	if err != nil {
		return outcome{}, err
	}
	out, err := task.Apply(agg.state, in, env, ids)
	if err != nil {
		return outcome{}, err
	}
	records, err := w.appendDerived(ctx, out.Derived)
	if err != nil {
		return outcome{}, err
	}
	if reason := rejectedReason(out.Derived); reason != nil {
		return outcome{seq: ev.Seq, rejected: reason}, nil
	}
	if err := w.saveTask(ctx, agg, out.State, in, records); err != nil {
		return outcome{}, err
	}
	if err := w.watchClientFailures(ctx, agg, out.State); err != nil {
		return outcome{}, err
	}
	if rec := out.State.Task.Record; suppliedMCPToken(rec.Spec) &&
		(rec.State == contract.TaskStateDone || rec.State == contract.TaskStateCancelled) {
		w.e.endedMCP = append(w.e.endedMCP, rec.ID)
	}
	if declinesCheck(out.Commands) {
		w.declined = true
	}
	if run := out.CloseRun; run != nil {
		w.releasable = true
		var reporting string
		if run.ReportingCommandID != nil {
			reporting = string(*run.ReportingCommandID)
		}
		_, err := w.q.CloseRunCommands(ctx, store.CloseRunCommandsParams{
			ReportingCommandID: reporting,
			EventID:            nullable(&ev.ID),
			Now:                string(ev.Ts),
			StageRunID:         nullable(&run.StageRunID),
		})
		if err != nil {
			return outcome{}, fmt.Errorf("engine: close commands of run %s: %w", run.StageRunID, err)
		}
	}
	if err := w.appendCommands(ctx, ev, records, out.Commands, ids, haltNotice{}); err != nil {
		return outcome{}, err
	}
	return outcome{seq: ev.Seq, state: out.State.Task.Record.State}, nil
}

// applyOps appends an ops-aggregate input and persists everything core/ops decides.
// accepted, when not nil, runs for an accepted input before its commands are queued.
func (w *writer) applyOps(
	ctx context.Context,
	ev contract.EventRecord,
	payload any,
	state ops.State,
	matched any,
	accepted func() error,
) (outcome, error) {
	ids, err := w.appendInput(ctx, &ev, payload)
	if err != nil {
		return outcome{}, err
	}
	out, err := ops.Apply(state, task.Input{Event: ev, Payload: payload}, matched, w.cfg, ids)
	if err != nil {
		return outcome{}, err
	}
	records, err := w.appendDerived(ctx, out.Derived)
	if err != nil {
		return outcome{}, err
	}
	if reason := rejectedReason(out.Derived); reason != nil {
		return outcome{seq: ev.Seq, rejected: reason}, nil
	}
	if accepted != nil {
		if err := accepted(); err != nil {
			return outcome{}, err
		}
	}
	if err := w.saveSwitches(ctx, state, out.State, ev, payload); err != nil {
		return outcome{}, err
	}
	set, isSwitch := payload.(contract.EventPayloadSwitchSet)
	if isSwitch && set.Kind == contract.SwitchKindPause && set.Value != nil && *set.Value == 2 {
		if err := w.haltRuns(ctx, ev, payload, ids); err != nil {
			return outcome{}, err
		}
	}
	// The prior state decides which way the halt moved: a halt on over a halt is no new stop.
	wasHalted := haltActive(state.Switches)
	pauseSet := isSwitch && set.Kind == contract.SwitchKindPause && set.Cause == contract.EventPayloadSwitchSetCauseOperator
	isHalt := set.Value != nil && *set.Value == 2
	halt := haltNotice{started: pauseSet && isHalt && !wasHalted, ended: pauseSet && !isHalt && wasHalted}
	if err := w.appendCommands(ctx, ev, records, out.Commands, ids, halt); err != nil {
		return outcome{}, err
	}
	return outcome{seq: ev.Seq}, nil
}

// taskEnv is the context the task aggregate applies in, with the switches in effect now.
func (w *writer) taskEnv(ctx context.Context, agg aggregate) (task.Env, error) {
	env := task.Env{
		Graph: agg.graph, Config: w.cfg, AgentSkillsCommit: w.skillsCommit, Roles: w.roles, Models: w.models, MCP: w.registry,
		OffAccounts: map[string]bool{}, OffCLIs: map[string]bool{}, SignedOut: map[string]bool{}, Members: agg.members,
	}
	if rec := agg.state.Task; rec != nil && rec.Record.Spec.ResultSchema != nil {
		canonical, err := resultschema.CanonicalClientSchema(rec.Record.Spec.ResultSchema)
		if err != nil {
			return task.Env{}, fmt.Errorf("engine: result schema of task %s: %w", rec.Record.ID, err)
		}
		env.ClientOutputSchema = &canonical
	}
	rows, err := w.q.ActiveSwitches(ctx)
	if err != nil {
		return task.Env{}, fmt.Errorf("engine: switches: %w", err)
	}
	for _, r := range rows {
		on := r.ValueInt.Valid && r.ValueInt.Int64 == 1
		switch contract.SwitchKind(r.Kind) {
		case contract.SwitchKindAccountOff:
			env.OffAccounts[r.Subject] = on
		case contract.SwitchKindCLIOff:
			env.OffCLIs[r.Subject] = on
		case contract.SwitchKindPause, contract.SwitchKindAgentSlots:
		}
	}
	signedOut, err := w.signedOutAccounts(ctx)
	if err != nil {
		return task.Env{}, err
	}
	for id := range signedOut {
		env.SignedOut[string(id)] = true
	}
	return env, nil
}

// haltNotice says whether an input started or ended a halt, for the notification.
type haltNotice struct{ started, ended bool }

// haltActive reports whether the pause switch is at 2 in state.
func haltActive(switches []ops.Switch) bool {
	return slices.ContainsFunc(switches, func(s ops.Switch) bool {
		return s.Kind == contract.SwitchKindPause && s.SupersededAt == nil && s.Value != nil && *s.Value == 2
	})
}

// haltRuns stops every active run the halt (pause 2) reaches, in the transaction that turned it on:
// one stop_job each with cause halted, through the stop path a cancel uses (INV-14). Runs that are
// waiting wait on; a run that starts later cannot, nothing is admitted while the halt holds.
func (w *writer) haltRuns(ctx context.Context, ev contract.EventRecord, payload any, ids task.IDSource) error {
	rows, err := w.q.ActiveStageRuns(ctx)
	if err != nil {
		return fmt.Errorf("engine: halt: %w", err)
	}
	for _, row := range rows {
		if row.State != string(contract.StageRunStateStarting) && row.State != string(contract.StageRunStateRunning) {
			continue
		}
		agg, err := w.loadTask(ctx, row.TaskID)
		if err != nil {
			return err
		}
		taskID := contract.UUID(row.TaskID)
		haltEv := ev
		haltEv.TaskID = &taskID
		in := task.Input{Event: haltEv, Payload: payload}
		env, err := w.taskEnv(ctx, agg)
		if err != nil {
			return err
		}
		out, err := task.Halt(agg.state, in, env, ids)
		if err != nil {
			return err
		}
		if len(out.Commands) == 0 {
			continue
		}
		if err := w.saveTask(ctx, agg, out.State, in, nil); err != nil {
			return err
		}
		for _, c := range out.Commands {
			if err := w.insertCommand(ctx, c.Record, c.Payload); err != nil {
				return err
			}
		}
	}
	return nil
}

// decide stamps the evaluator's proposal as an input and applies it. A proposal
// its aggregate rejects would be proposed again forever, so it fails loudly and
// rolls back.
func (w *writer) decide(ctx context.Context, decision task.Input) error {
	ev := decision.Event
	ev.ID = w.e.newID()
	var result outcome
	if expiry, ok := decision.Payload.(contract.EventPayloadSwitchSet); ok {
		expiry.SwitchID = w.e.newID()
		switches, err := w.switches(ctx, activeSwitchesOnly)
		if err != nil {
			return err
		}
		if result, err = w.applyOps(ctx, ev, expiry, ops.State{Switches: switches}, nil, nil); err != nil {
			return err
		}
	} else {
		if ev.TaskID == nil {
			return errors.New("engine: " + string(ev.Kind) + " decision names no task")
		}
		agg, err := w.loadTask(ctx, string(*ev.TaskID))
		if err != nil {
			return err
		}
		admitted, _ := decision.Payload.(contract.EventPayloadStageRunAdmitted)
		if result, err = w.applyAdmission(ctx, ev, decision.Payload, agg, admitted.Batch); err != nil {
			return err
		}
	}
	if result.rejected != nil {
		return errors.New("engine: " + string(ev.Kind) + " decision rejected: " + string(*result.rejected))
	}
	return nil
}

// payloadMap is the wire map form of a typed payload, as notify.For reads it.
func payloadMap(payload any) (map[string]any, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("engine: encode payload: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("engine: payload is not an object: %w", err)
	}
	return out, nil
}

package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// saveTask writes the rows an accepted task input changed. derived are that
// input's appended events: they carry the seq of new runs and the id of new gates.
func (w *writer) saveTask(
	ctx context.Context,
	before aggregate,
	after task.State,
	in task.Input,
	derived []contract.EventRecord,
) error {
	if after.Task == nil {
		return errors.New("engine: accepted input left no task")
	}
	if err := w.saveTaskRow(ctx, before, *after.Task, in); err != nil {
		return err
	}
	// Existing runs come first in creation order, so an ending run frees its lease before a successor appears.
	for _, run := range after.Runs {
		i := slices.IndexFunc(before.state.Runs, func(r task.Run) bool { return r.Record.ID == run.Record.ID })
		var old contract.StageRunRecord
		var oldGen int
		var oldBatch contract.UUID
		if i >= 0 {
			old, oldGen, oldBatch = before.state.Runs[i].Record, before.state.Runs[i].CapacityGen, before.state.Runs[i].Batch
			// A view re-read in a new history may differ in its generation only.
			if reflect.DeepEqual(old, run.Record) && oldGen == run.CapacityGen && oldBatch == run.Batch {
				continue
			}
		} else if err := w.insertRun(ctx, run.Record, derived); err != nil {
			return err
		}
		if err := w.updateRun(ctx, run, in); err != nil {
			return err
		}
		if run.Record.Capacity != nil && (!reflect.DeepEqual(old.Capacity, run.Record.Capacity) || oldGen != run.CapacityGen) {
			if err := w.updateRunCapacity(ctx, run); err != nil {
				return err
			}
		}
		if err := w.insertInvocations(ctx, old, run.Record, in.Event.ID); err != nil {
			return err
		}
	}
	if started, ok := in.Payload.(contract.EventPayloadStageRunStarted); ok && started.Process != nil {
		pid, startTime := int64(started.Process.Pid), int64(started.Process.PidStartTime)
		boot := string(started.Process.BootID)
		_, err := w.q.SetStageRunProcess(ctx, store.SetStageRunProcessParams{
			ID:           string(*in.Event.StageRunID),
			Pid:          sql.NullInt64{Int64: pid, Valid: true},
			PidStartTime: sql.NullInt64{Int64: startTime, Valid: true},
			BootID:       sql.NullString{String: boot, Valid: true},
		})
		if err != nil {
			return fmt.Errorf("engine: record process: %w", err)
		}
	}
	for _, gate := range after.Gates {
		i := slices.IndexFunc(before.state.Gates, func(g contract.GateRecord) bool { return g.ID == gate.ID })
		var err error
		switch {
		case i < 0:
			err = w.insertGate(ctx, gate, derived)
		case !reflect.DeepEqual(before.state.Gates[i], gate):
			err = w.updateGate(ctx, gate)
		}
		if err != nil {
			return fmt.Errorf("engine: save gate %s: %w", gate.ID, err)
		}
	}
	return nil
}

func (w *writer) saveTaskRow(ctx context.Context, before aggregate, after task.Task, in task.Input) error {
	rec := after.Record
	var outcomeCode, outcomeJSON sql.NullString
	if rec.Outcome != nil {
		raw, err := json.Marshal(rec.Outcome)
		if err != nil {
			return fmt.Errorf("engine: encode outcome: %w", err)
		}
		outcomeCode = nullable(&rec.Outcome.Code)
		outcomeJSON = sql.NullString{String: string(raw), Valid: true}
	}
	if before.state.Task == nil {
		spec, err := json.Marshal(rec.Spec)
		if err != nil {
			return fmt.Errorf("engine: encode spec: %w", err)
		}
		var primary sql.NullString
		for _, repo := range rec.Spec.Repos {
			if repo.Kind == contract.RepoKindPrimary {
				primary = nullable(&repo.RepoID)
			}
		}
		resume, err := encodeResume(rec.Resume)
		if err != nil {
			return err
		}
		err = w.q.InsertTask(ctx, store.InsertTaskParams{
			ID:             string(rec.ID),
			Seq:            int64(rec.Seq),
			SourceKind:     string(rec.Source.Kind),
			SourceID:       rec.Source.ID,
			IdempotencyKey: string(rec.Spec.IdempotencyKey),
			SubmitSha256:   string(rec.SubmitSHA256),
			SpecJson:       string(spec),
			Title:          rec.Spec.Title,
			WorkTypeSha256: string(rec.WorkType.SHA256),
			PriorityClass:  string(rec.Spec.PriorityClass),
			Tier:           string(rec.Spec.Tier),
			Role:           nullable(rec.Spec.Role),
			PrimaryRepo:    primary,
			State:          string(rec.State),
			CurrentStage:   nullable(rec.CurrentStage),
			EnqueuedAt:     string(rec.CreatedAt),
			EnqueueSeq:     int64(after.EnqueueSeq),
			CreatedAt:      string(rec.CreatedAt),
			UpdatedAt:      string(rec.UpdatedAt),
			RerunOfTaskID:  nullable(rec.RerunOfTaskID),
			NotifyOnEnd:    flag(before.notifyOnEnd),
			ResumeJson:     resume,
			ModelDataUse:   nullable(rec.ModelDataUse),
		})
		if err != nil {
			return fmt.Errorf("engine: create task %s: %w", rec.ID, err)
		}
		return w.saveLabels(ctx, rec.ID, nil, rec.Labels)
	}
	if err := w.saveLabels(ctx, rec.ID, before.state.Task.Record.Labels, rec.Labels); err != nil {
		return err
	}
	if reflect.DeepEqual(*before.state.Task, after) {
		return nil
	}
	// A new queue position starts a new wait at this input, and so does a running task a halt returns to
	// the queue with its position kept: the time it ran is no queue wait.
	enqueuedAt := before.enqueuedAt
	if after.EnqueueSeq != before.state.Task.EnqueueSeq ||
		(rec.State == contract.TaskStateQueued && before.state.Task.Record.State == contract.TaskStateRunning) {
		enqueuedAt = string(in.Event.Ts)
	}
	n, err := w.q.UpdateTask(ctx, store.UpdateTaskParams{
		ID:             string(rec.ID),
		State:          string(rec.State),
		PendingIntent:  nullable(rec.PendingIntent),
		OutcomeCode:    outcomeCode,
		OutcomeJson:    outcomeJSON,
		CurrentStage:   nullable(rec.CurrentStage),
		EnqueuedAt:     enqueuedAt,
		EnqueueSeq:     int64(after.EnqueueSeq),
		UpdatedAt:      string(rec.UpdatedAt),
		ClosedAt:       nullable(rec.ClosedAt),
		PriorityClass:  string(rec.EffectivePriorityClass),
		WorkTypeSha256: string(rec.WorkType.SHA256),
		ModelDataUse:   nullable(rec.ModelDataUse),
		ArchivedAt:     nullable(rec.ArchivedAt),
	})
	return oneRow(n, err, "task "+string(rec.ID))
}

// saveLabels writes the difference between a task's stored labels and its new ones.
func (w *writer) saveLabels(ctx context.Context, taskID contract.UUID, before, after []contract.TaskLabel) error {
	for _, label := range after {
		if !slices.Contains(before, label) {
			if err := w.q.InsertTaskLabel(ctx, string(taskID), string(label)); err != nil {
				return fmt.Errorf("engine: label %s of %s: %w", label, taskID, err)
			}
		}
	}
	for _, label := range before {
		if !slices.Contains(after, label) {
			if err := w.q.DeleteTaskLabel(ctx, string(taskID), string(label)); err != nil {
				return fmt.Errorf("engine: unlabel %s of %s: %w", label, taskID, err)
			}
		}
	}
	return nil
}

func (w *writer) insertRun(ctx context.Context, rec contract.StageRunRecord, derived []contract.EventRecord) error {
	i := slices.IndexFunc(derived, func(d contract.EventRecord) bool {
		return d.Kind == contract.EventKindStageRunCreated && d.StageRunID != nil && *d.StageRunID == rec.ID
	})
	if i < 0 {
		return errors.New("engine: new run " + string(rec.ID) + " has no stage_run.created")
	}
	err := w.q.InsertStageRun(ctx, store.InsertStageRunParams{
		ID:          string(rec.ID),
		TaskID:      string(rec.TaskID),
		Stage:       string(rec.Stage),
		Kind:        string(rec.Kind),
		Attempt:     int64(rec.Attempt),
		State:       string(rec.State),
		CreatedSeq:  int64(derived[i].Seq),
		RetryAfter:  nullable(rec.RetryAfter),
		ResumedFrom: nullable(rec.ResumedFrom),
		Role:        nullable(rec.Role),
		CreatedAt:   string(rec.CreatedAt),
	})
	if err != nil {
		return fmt.Errorf("engine: create run %s: %w", rec.ID, err)
	}
	return nil
}

func (w *writer) updateRun(ctx context.Context, run task.Run, in task.Input) error {
	rec := run.Record
	var version, commit sql.NullString
	if b := rec.FaroBuild; b != nil {
		version, commit = nullable(&b.Version), nullable(&b.Commit)
	}
	arg := store.UpdateStageRunParams{
		ID:                    string(rec.ID),
		State:                 string(rec.State),
		FailureClass:          nullable(rec.FailureClass),
		FailureSignature:      nullable(rec.FailureSignature),
		FailureDetail:         nullable(rec.FailureDetail),
		StopCause:             nullable(rec.StopCause),
		RepoLeaseFencingToken: nullableInt(rec.RepoLeaseFencingToken),
		PromptSha256:          nullable(rec.PromptSHA256),
		AgentSkillsCommit:     nullable(rec.AgentSkillsCommit),
		SessionID:             nullable(rec.SessionID),
		CliVersion:            nullable(rec.CLIVersion),
		CliVersionUntested:    flag(rec.CLIVersionUntested),
		FaroVersion:           version,
		FaroCommit:            commit,
		Unit:                  nullable(rec.Unit),
		RunDir:                nullable(rec.RunDir),
		WorkspacePath:         nullable(rec.WorkspacePath),
		TempDir:               nullable(rec.TempDir),
		StartedAt:             nullable(rec.StartedAt),
		EndedAt:               nullable(rec.EndedAt),
		RunningS:              int64(rec.RunningS),
		ResultSchema:          nullable(rec.ResultSchema),
		RoutingKey:            nullable(rec.RoutingKey),
		TreeSha:               nullable(rec.TreeSHA),
		LandingBatch:          sql.NullString{String: string(run.Batch), Valid: run.Batch != ""},
	}
	if rec.Output != nil {
		raw, err := json.Marshal(rec.Output)
		if err != nil {
			return fmt.Errorf("engine: encode output: %w", err)
		}
		arg.OutputJson = sql.NullString{String: string(raw), Valid: true}
	}
	if rec.PartialOutput != nil {
		raw, err := json.Marshal(rec.PartialOutput)
		if err != nil {
			return fmt.Errorf("engine: encode partial output: %w", err)
		}
		arg.PartialOutputJson = sql.NullString{String: string(raw), Valid: true}
	}
	if route := rec.Route; route != nil {
		arg.ResolvedCli = nullable(&route.CLI)
		arg.ResolvedModel = nullable(&route.Model)
		arg.ResolvedEffort = nullable(&route.Effort)
		arg.RequestedModel = nullable(route.RequestedModel)
		arg.AccountID = nullable(&route.AccountID)
		arg.RouteSource = nullable(&route.Source)
	}
	admitted, ok := in.Payload.(contract.EventPayloadStageRunAdmitted)
	if ok && admitted.RepoLease != nil && in.Event.StageRunID != nil && *in.Event.StageRunID == rec.ID {
		arg.RepoLeaseRepoID = nullable(&admitted.RepoLease.RepoID)
	}
	if rec.BrokerRef != nil {
		arg.BrokerRef = nullableRef(*rec.BrokerRef)
	}
	if tr := rec.Transcript; tr != nil {
		bytes, start, end := tr.Bytes, tr.OffsetStart, tr.OffsetEnd
		arg.TranscriptPath = nullable(&tr.Path)
		arg.TranscriptSha256 = nullable(&tr.SHA256)
		arg.TranscriptBytes = nullableInt(&bytes)
		arg.TranscriptOffsetStart = nullableInt(&start)
		arg.TranscriptOffsetEnd = nullableInt(&end)
	}
	if rec.Result != nil {
		raw, err := json.Marshal(rec.Result)
		if err != nil {
			return fmt.Errorf("engine: encode result: %w", err)
		}
		arg.ResultJson = sql.NullString{String: string(raw), Valid: true}
	}
	if ended, ok := in.Payload.(contract.EventPayloadStageRunEnded); ok && in.Event.StageRunID != nil &&
		*in.Event.StageRunID == rec.ID && len(ended.LimitWindows) > 0 {
		raw, err := json.Marshal(ended.LimitWindows)
		if err != nil {
			return fmt.Errorf("engine: encode limit windows: %w", err)
		}
		arg.LimitWindowsJson = sql.NullString{String: string(raw), Valid: true}
	}
	n, err := w.q.UpdateStageRun(ctx, arg)
	return oneRow(n, err, "run "+string(rec.ID))
}

// updateRunCapacity persists the capacity observation the aggregate accepted.
func (w *writer) updateRunCapacity(ctx context.Context, run task.Run) error {
	observed := run.Record.Capacity
	var usage sql.NullString
	if observed.Usage != nil {
		raw, err := json.Marshal(observed.Usage)
		if err != nil {
			return fmt.Errorf("engine: encode broker usage: %w", err)
		}
		usage = sql.NullString{String: string(raw), Valid: true}
	}
	n, err := w.q.UpdateStageRunCapacity(ctx, store.UpdateStageRunCapacityParams{
		ID:             string(run.Record.ID),
		BrokerRef:      nullableRef(observed.Ref),
		BrokerStatus:   nullable(&observed.Status),
		BrokerReason:   nullable(observed.Reason),
		BrokerVersion:  sql.NullInt64{Int64: int64(observed.Version), Valid: true},
		BrokerSettled:  flag(observed.Settled),
		BrokerUsage:    usage,
		BrokerWaitedMs: nullableInt(observed.WaitedMs),
	})
	return oneRow(n, err, "capacity of run "+string(run.Record.ID))
}

func (w *writer) insertInvocations(
	ctx context.Context,
	before, after contract.StageRunRecord,
	eventID contract.UUID,
) error {
	for _, inv := range after.Invocations {
		if slices.ContainsFunc(before.Invocations, func(i contract.Invocation) bool { return i.N == inv.N }) {
			continue
		}
		u := inv.Usage
		err := w.q.InsertInvocation(ctx, store.InsertInvocationParams{
			StageRunID:       string(after.ID),
			N:                int64(inv.N),
			Kind:             string(inv.Kind),
			SessionID:        nullable(inv.SessionID),
			StartedAt:        string(inv.StartedAt),
			EndedAt:          nullable(inv.EndedAt),
			ExitCode:         nullableInt(inv.ExitCode),
			TerminalEvent:    flag(inv.TerminalEvent),
			ModelReported:    nullable(inv.ModelReported),
			InputTokens:      int64(u.InputTokens),
			OutputTokens:     int64(u.OutputTokens),
			CacheReadTokens:  int64(u.CacheReadTokens),
			CacheWriteTokens: int64(u.CacheWriteTokens),
			ReasoningTokens:  nullableInt((*int)(u.ReasoningTokens)),
			CostUsd:          nullable((*contract.Decimal)(u.CostUSD)),
			UsagePartial:     flag(u.Partial),
			StdoutSha256:     string(inv.Stdout.SHA256),
			StdoutBytes:      int64(inv.Stdout.Bytes),
			StderrSha256:     string(inv.Stderr.SHA256),
			StderrBytes:      int64(inv.Stderr.Bytes),
			EventID:          string(eventID),

			ReportedTotalCostUsd: nullable((*contract.Decimal)(inv.ReportedTotalCostUSD)),
		})
		if err != nil {
			return fmt.Errorf("engine: record invocation %d of run %s: %w", inv.N, after.ID, err)
		}
	}
	return nil
}

func (w *writer) insertGate(ctx context.Context, gate contract.GateRecord, derived []contract.EventRecord) error {
	i := slices.IndexFunc(derived, func(d contract.EventRecord) bool {
		return d.Kind == contract.EventKindGateOpened && d.Payload["gate_id"] == string(gate.ID)
	})
	if i < 0 {
		return errors.New("engine: new gate has no gate.opened")
	}
	options, err := json.Marshal(gate.Options)
	if err != nil {
		return err
	}
	gateContext, err := json.Marshal(gate.Context)
	if err != nil {
		return err
	}
	actors, err := json.Marshal(gate.AllowedActors)
	if err != nil {
		return err
	}
	notes, err := encodeNotes(gate.Notes)
	if err != nil {
		return err
	}
	return w.q.InsertGate(ctx, store.InsertGateParams{
		ID:                string(gate.ID),
		TaskID:            string(gate.TaskID),
		StageRunID:        nullable(gate.StageRunID),
		Kind:              string(gate.Kind),
		State:             string(gate.State),
		Question:          gate.Question,
		OptionsJson:       string(options),
		DefaultOption:     string(gate.DefaultOption),
		Deadline:          nullable(gate.Deadline),
		AllowedActorsJson: string(actors),
		ContextJson:       string(gateContext),
		OpenedEventID:     string(derived[i].ID),
		OpenedAt:          string(gate.OpenedAt),
		NotesJson:         notes,
	})
}

// encodeNotes is a gate's notes as its notes_json column holds them, an empty list for none.
func encodeNotes(notes []contract.Note) (string, error) {
	if len(notes) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(notes)
	if err != nil {
		return "", fmt.Errorf("engine: encode gate notes: %w", err)
	}
	return string(raw), nil
}

func (w *writer) updateGate(ctx context.Context, gate contract.GateRecord) error {
	notes, err := encodeNotes(gate.Notes)
	if err != nil {
		return err
	}
	arg := store.UpdateGateParams{ID: string(gate.ID), State: string(gate.State), ClosedAt: nullable(gate.ClosedAt), NotesJson: notes}
	if a := gate.Answer; a != nil {
		arg.AnswerOption = nullable(&a.Option)
		arg.AnswerActorKind = nullable(&a.Actor.Kind)
		arg.AnswerActorID = nullable(&a.Actor.ID)
		arg.AnswerReason = nullable(a.Reason)
		arg.AnswerEventID = nullable(&a.EventID)
	}
	n, err := w.q.UpdateGate(ctx, arg)
	return oneRow(n, err, "gate "+string(gate.ID))
}

// saveSwitches supersedes before it inserts: one active row per kind.
func (w *writer) saveSwitches(
	ctx context.Context,
	before, after ops.State,
	ev contract.EventRecord,
	payload any,
) error {
	existing := map[contract.UUID]bool{}
	for _, sw := range before.Switches {
		existing[sw.ID] = true
	}
	for _, sw := range after.Switches {
		if !existing[sw.ID] || sw.SupersededAt == nil {
			continue
		}
		n, err := w.q.SupersedeSwitch(ctx, store.SupersedeSwitchParams{ID: string(sw.ID), Now: string(*sw.SupersededAt)})
		if err := oneRow(n, err, "switch "+string(sw.ID)); err != nil {
			return err
		}
	}
	for _, sw := range after.Switches {
		if existing[sw.ID] {
			continue
		}
		set, ok := payload.(contract.EventPayloadSwitchSet)
		if !ok {
			return errors.New("engine: new switch without a switch.set input")
		}
		err := w.q.InsertSwitch(ctx, store.InsertSwitchParams{
			ID:         string(sw.ID),
			Kind:       string(sw.Kind),
			Subject:    sw.Subject,
			ValueInt:   nullableInt(sw.Value),
			Cause:      string(set.Cause),
			ActorKind:  string(ev.Actor.Kind),
			ActorID:    ev.Actor.ID,
			Reason:     string(set.Reason),
			CreatedAt:  string(sw.CreatedAt),
			ExpiresAt:  nullable(sw.ExpiresAt),
			SetEventID: string(ev.ID),
		})
		if err != nil {
			return fmt.Errorf("engine: set switch %s: %w", sw.Kind, err)
		}
	}
	return nil
}

func oneRow(n int64, err error, what string) error {
	if err != nil {
		return fmt.Errorf("engine: update %s: %w", what, err)
	}
	if n != 1 {
		return fmt.Errorf("engine: update %s matched %d rows", what, n)
	}
	return nil
}

func nullable[T ~string](v *T) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(*v), Valid: true}
}

func nullableInt[T ~int | ~int64](v *T) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

// nullableRef stores a broker reference as its JSON text, NULL for none.
func nullableRef(ref contract.BrokerRef) sql.NullString {
	return sql.NullString{String: string(ref), Valid: len(ref) != 0}
}

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// encodeResume is a task's resume record as its resume_json column holds it, NULL for a task that was not resumed.
func encodeResume(resume *contract.TaskResume) (sql.NullString, error) {
	if resume == nil {
		return sql.NullString{}, nil
	}
	raw, err := json.Marshal(resume)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("engine: encode resume: %w", err)
	}
	return sql.NullString{String: string(raw), Valid: true}, nil
}

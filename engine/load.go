package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/store"
)

// Bounds that select every switch row: all pause history, or only the active rows.
const (
	allSwitchHistory   = "0001-01-01T00:00:00Z"
	activeSwitchesOnly = "9999-12-31T23:59:59.999999999Z"
)

// writer is the view of one writer transaction.
type writer struct {
	e *Engine
	// cfg is the configuration as of this transaction's start, so one input never sees a
	// reload halfway.
	cfg contract.Config
	// models and registry are the model catalog and MCP registry applied with cfg.
	models   pricing.Catalog
	registry mcp.Registry
	// skillsCommit and roles are the agent-skills commit and the bridge of every role there, read just
	// before this transaction by a writer that takes or prepares work; empty in a read.
	skillsCommit contract.GitSHA
	roles        map[string]contract.RoleBridge
	q            *store.Queries
	// db is the transaction q is bound to, for a check that reads it directly.
	db store.DBTX
	// releasable marks that the transaction may have freed capacity: a run ended,
	// or a unit was recorded quiet.
	releasable bool
	// declined marks that the transaction recorded the host's decline of a check.
	declined bool
	// live offers a read what only the running daemon knows; its zero value offers nothing.
	live Live
	// declCache keeps every declaration this transaction already decoded, by sha256, so a read
	// touching many tasks of a few work types (a list, the queue's snapshot) decodes each one once.
	declCache map[string]declaration
}

func (e *Engine) writer(db store.DBTX) *writer {
	a := e.applied.Load()
	return &writer{e: e, cfg: a.cfg, models: a.models, registry: a.registry, q: store.New(db), db: db}
}

// skillsView is one reading of the agent-skills port.
type skillsView struct {
	commit contract.GitSHA
	roles  map[string]contract.RoleBridge
}

// skills reads the port. It runs before the writer turn: a fetch is slow and holds no lock.
func (e *Engine) skills(ctx context.Context) (skillsView, error) {
	return Live{Roles: e.roles}.skills(ctx)
}

// with is w that judges roles by v.
func (w *writer) with(v skillsView) *writer {
	w.skillsCommit, w.roles = v.commit, v.roles
	return w
}

// declaration is a pinned work type with its stage graph.
type declaration struct {
	decl  contract.WorkType
	graph *graph.Graph
}

// aggregate is a loaded task aggregate. A zero state means the task does not exist.
type aggregate struct {
	state      task.State
	decl       contract.WorkType
	graph      *graph.Graph
	enqueuedAt string
	// unavailable is set only by a task read (loadTaskForRead) whose full declaration cannot be
	// decoded: view then holds what the list reads' projection yields, or nothing when it too fails,
	// and graph is nil.
	view        contract.WorkType
	unavailable *contract.PipelineUnavailable
	// notifyOnEnd is the effective value a fresh intake computed; meaningless
	// once the task exists, since InsertTask alone writes it.
	notifyOnEnd bool
	// members are the job parts of the batch an admission of this task's integrate run carries.
	members []contract.IntegrateMemberSpec
}

// requireGraph refuses a write that needs the stage graph on a task whose pin no longer builds one, so the
// caller gets a typed 409 naming the pin instead of an internal error (the read load leaves the graph nil).
func (a aggregate) requireGraph() *Refusal {
	if a.graph != nil || a.state.Task == nil {
		return nil
	}
	ref := a.state.Task.Record.WorkType
	return refuse(contract.ErrorCodeWorkTypeUnusable, fmt.Sprintf(
		"work type %s version %d (sha256 %s) pinned by the task no longer builds a stage graph", ref.Name, ref.Version, ref.SHA256))
}

// decodeStored strictly decodes a stored or reported document, failing closed.
func decodeStored[T any](schema string, raw []byte) (T, error) {
	v, err := decode.Decode(schema, raw)
	return decoded[T](schema, v, err)
}

// decodeHistory decodes a document an earlier release may have stored (a pinned declaration, a task
// spec, a start job), tolerating only members a later release removed (decode.DecodeHistory).
func decodeHistory[T any](schema string, raw []byte) (T, error) {
	v, err := decode.DecodeHistory(schema, raw)
	return decoded[T](schema, v, err)
}

func decoded[T any](schema string, v any, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, fmt.Errorf("engine: %s: %w", schema, err)
	}
	typed, ok := v.(*T)
	if !ok {
		return zero, errors.New("engine: " + schema + ": unexpected decoded type")
	}
	return *typed, nil
}

func (w *writer) declaration(ctx context.Context, sha string) (declaration, error) {
	if d, ok := w.declCache[sha]; ok {
		return d, nil
	}
	raw, err := w.q.WorkTypeBySHA(ctx, sha)
	if err != nil {
		return declaration{}, fmt.Errorf("engine: work type %s: %w", sha, err)
	}
	decl, err := decodeHistory[contract.WorkType]("faro/work-type.v2", []byte(raw))
	if err != nil {
		return declaration{}, err
	}
	results, err := w.stageResults(ctx, decl)
	if err != nil {
		return declaration{}, fmt.Errorf("engine: work type %s: %w", sha, err)
	}
	g, err := graph.New(decl, results)
	if err != nil {
		return declaration{}, fmt.Errorf("engine: work type %s: %w", sha, err)
	}
	d := declaration{decl: decl, graph: g}
	if w.declCache == nil {
		w.declCache = map[string]declaration{}
	}
	w.declCache[sha] = d
	return d, nil
}

// projectedDeclaration is the read projection of one stored declaration, or the marker saying why
// it has none.
func (w *writer) projectedDeclaration(ctx context.Context, sha string) (contract.WorkType, *contract.PipelineUnavailable, error) {
	decls, unreadable, err := w.declarationsByShas(ctx, []string{sha})
	if err != nil {
		return contract.WorkType{}, nil, err
	}
	return decls[sha], unreadable[sha], nil
}

// declarationsByShas projects every distinct declaration of shas in one statement (projectDeclaration),
// for a list read's pipeline nodes and a queue snapshot's queued-task entries: it never reads a result
// schema or builds the execution graph, since both need only decl.Stages, decl.Edges, decl.Entry
// and decl.Name. A declaration that cannot be projected is left out of decls and named in unreadable,
// so one bad row never fails the read.
func (w *writer) declarationsByShas(ctx context.Context, shas []string) (decls map[string]contract.WorkType, unreadable map[string]*contract.PipelineUnavailable, err error) {
	decls = make(map[string]contract.WorkType, len(shas))
	unreadable = map[string]*contract.PipelineUnavailable{}
	if len(shas) == 0 {
		return decls, unreadable, nil
	}
	raw, err := json.Marshal(shas)
	if err != nil {
		return nil, nil, fmt.Errorf("engine: declaration shas: %w", err)
	}
	rows, err := w.q.DeclarationsForShas(ctx, string(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("engine: declarations: %w", err)
	}
	for _, r := range rows {
		decl, err := projectDeclaration([]byte(r.DeclarationJson))
		if err != nil {
			unreadable[r.Sha256] = unavailableMarker(ctx, r.Sha256, err)
			continue
		}
		decls[r.Sha256] = decl
	}
	return decls, unreadable, nil
}

// appliedDeclarations strictly decodes the full declarations of shas in one statement. Only for
// declarations the running config applied: today's schema wrote them, so a failure is a real
// fault, never an old pin (those go through declarationsByShas's projection).
func (w *writer) appliedDeclarations(ctx context.Context, shas []string) (map[string]contract.WorkType, error) {
	decls := make(map[string]contract.WorkType, len(shas))
	if len(shas) == 0 {
		return decls, nil
	}
	raw, err := json.Marshal(shas)
	if err != nil {
		return nil, fmt.Errorf("engine: declaration shas: %w", err)
	}
	rows, err := w.q.DeclarationsForShas(ctx, string(raw))
	if err != nil {
		return nil, fmt.Errorf("engine: declarations: %w", err)
	}
	for _, r := range rows {
		decl, err := decodeStored[contract.WorkType]("faro/work-type.v2", []byte(r.DeclarationJson))
		if err != nil {
			return nil, err
		}
		decls[r.Sha256] = decl
	}
	return decls, nil
}

// distinctShas lists shas once each, in first-seen order.
func distinctShas(shas []string) []string {
	seen := make(map[string]bool, len(shas))
	out := make([]string, 0, len(shas))
	for _, sha := range shas {
		if !seen[sha] {
			seen[sha] = true
			out = append(out, sha)
		}
	}
	return out
}

// stageResults reads the registered result schema of every execute stage decl names, re-deriving
// each one's agent-facing wire from its registered bytes so the graph never stores it twice.
func (w *writer) stageResults(ctx context.Context, decl contract.WorkType) ([]graph.Result, error) {
	seen := make(map[contract.OutputContract]bool, len(decl.Stages))
	var results []graph.Result
	for _, stage := range decl.Stages {
		if stage.Kind != contract.StageKindExecute || stage.Agent == nil || seen[stage.Agent.ResultSchema] {
			continue
		}
		seen[stage.Agent.ResultSchema] = true
		row, err := w.q.ResultSchemaByID(ctx, string(stage.Agent.ResultSchema))
		if err != nil {
			return nil, fmt.Errorf("result schema %s: %w", stage.Agent.ResultSchema, err)
		}
		name, ok := strings.CutPrefix(row.ID, "faro/")
		if !ok {
			return nil, fmt.Errorf("result schema %s: id has no faro/ prefix", row.ID)
		}
		s, err := resultschema.Parse(name+".json", []byte(row.SchemaJson))
		if err != nil {
			return nil, fmt.Errorf("result schema %s: %w", row.ID, err)
		}
		results = append(results, graph.Result{
			ID: s.ID(), SHA256: s.SHA256(), Schema: string(s.JSON()), Wire: string(s.Wire()),
			RoutingKeys: s.RoutingKeys(), Members: s.Members(), Question: s.HasQuestion(),
		})
	}
	return results, nil
}

func (w *writer) loadTask(ctx context.Context, id string) (aggregate, error) {
	return w.loadTaskWith(ctx, id, false)
}

// loadTaskForRead is loadTask for a detail read or a write that may need no graph: a declaration an
// earlier release stored that no longer decodes in full or builds no graph leaves the task loaded with
// its pipeline's view (or marked unavailable) and a nil graph.
func (w *writer) loadTaskForRead(ctx context.Context, id string) (aggregate, error) {
	return w.loadTaskWith(ctx, id, true)
}

func (w *writer) loadTaskWith(ctx context.Context, id string, tolerant bool) (aggregate, error) {
	row, err := w.q.GetTask(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return aggregate{}, nil
	}
	if err != nil {
		return aggregate{}, fmt.Errorf("engine: task %s: %w", id, err)
	}
	decl, err := w.declaration(ctx, row.WorkTypeSha256)
	var view contract.WorkType
	var unavailable *contract.PipelineUnavailable
	switch {
	case err == nil:
		view = decl.decl
	case tolerant:
		if view, unavailable, err = w.projectedDeclaration(ctx, row.WorkTypeSha256); err != nil {
			return aggregate{}, err
		}
	default:
		return aggregate{}, err
	}
	spec, err := decodeHistory[contract.TaskSpec]("faro/task-spec.v1", []byte(row.SpecJson))
	if err != nil {
		return aggregate{}, err
	}
	record := contract.TaskRecord{
		ID:   contract.UUID(row.ID),
		Seq:  contract.Seq(row.Seq),
		Spec: spec,
		WorkType: contract.WorkTypeRef{
			Name:    contract.Key(row.WorkTypeName),
			SHA256:  contract.SHA256(row.WorkTypeSha256),
			Version: int(row.WorkTypeVersion),
		},
		SubmitSHA256:           contract.SHA256(row.SubmitSha256),
		Source:                 contract.Actor{Kind: contract.ActorKind(row.SourceKind), ID: row.SourceID},
		State:                  contract.TaskState(row.State),
		EffectivePriorityClass: contract.PriorityClass(row.PriorityClass),
		CurrentStage:           optional[contract.Key](row.CurrentStage),
		RerunOfTaskID:          optional[contract.UUID](row.RerunOfTaskID),
		PendingIntent:          optional[contract.PendingIntent](row.PendingIntent),
		CreatedAt:              contract.Timestamp(row.CreatedAt),
		UpdatedAt:              contract.Timestamp(row.UpdatedAt),
		ClosedAt:               optional[contract.Timestamp](row.ClosedAt),
		ArchivedAt:             optional[contract.Timestamp](row.ArchivedAt),
		ModelDataUse:           optional[contract.DataUse](row.ModelDataUse),
		Labels:                 []contract.TaskLabel{},
	}
	if row.ResumeJson.Valid {
		var resume contract.TaskResume
		if err := json.Unmarshal([]byte(row.ResumeJson.String), &resume); err != nil {
			return aggregate{}, fmt.Errorf("engine: task %s resume: %w", id, err)
		}
		record.Resume = &resume
	}
	labels, err := w.q.TaskLabels(ctx, id)
	if err != nil {
		return aggregate{}, fmt.Errorf("engine: labels of %s: %w", id, err)
	}
	for _, label := range labels {
		record.Labels = append(record.Labels, contract.TaskLabel(label))
	}
	if row.OutcomeJson.Valid {
		var outcome contract.Outcome
		if err := json.Unmarshal([]byte(row.OutcomeJson.String), &outcome); err != nil {
			return aggregate{}, fmt.Errorf("engine: task %s outcome: %w", id, err)
		}
		record.Outcome = &outcome
	}
	runs, err := w.loadRuns(ctx, id)
	if err != nil {
		return aggregate{}, err
	}
	gates, err := w.loadGates(ctx, id)
	if err != nil {
		return aggregate{}, err
	}
	return aggregate{
		state: task.State{
			Task:  &task.Task{Record: record, EnqueueSeq: contract.Seq(row.EnqueueSeq)},
			Runs:  runs,
			Gates: gates,
		},
		decl:        decl.decl,
		graph:       decl.graph,
		view:        view,
		unavailable: unavailable,
		enqueuedAt:  row.EnqueuedAt,
	}, nil
}

func (w *writer) loadRuns(ctx context.Context, taskID string) ([]task.Run, error) {
	rows, err := w.q.TaskStageRuns(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("engine: stage runs of %s: %w", taskID, err)
	}
	invocations, err := w.q.TaskInvocations(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("engine: invocations of %s: %w", taskID, err)
	}
	var runs []task.Run
	for _, r := range rows {
		rec := contract.StageRunRecord{
			ID:                    contract.UUID(r.ID),
			TaskID:                contract.UUID(r.TaskID),
			Stage:                 contract.Key(r.Stage),
			Kind:                  contract.StageKind(r.Kind),
			Attempt:               int(r.Attempt),
			State:                 contract.StageRunState(r.State),
			RetryAfter:            optional[contract.Timestamp](r.RetryAfter),
			FailureClass:          optional[contract.FailureClass](r.FailureClass),
			FailureSignature:      optional[contract.SHA256](r.FailureSignature),
			FailureDetail:         optional[string](r.FailureDetail),
			StopCause:             optional[contract.StopCause](r.StopCause),
			Role:                  optional[contract.Key](r.Role),
			PromptSHA256:          optional[contract.SHA256](r.PromptSha256),
			AgentSkillsCommit:     optional[contract.GitSHA](r.AgentSkillsCommit),
			SessionID:             optional[string](r.SessionID),
			CLIVersion:            optional[string](r.CliVersion),
			CLIVersionUntested:    r.CliVersionUntested == 1,
			Unit:                  optional[string](r.Unit),
			RunDir:                optional[contract.RelPath](r.RunDir),
			WorkspacePath:         optional[contract.AbsPath](r.WorkspacePath),
			TempDir:               optional[contract.AbsPath](r.TempDir),
			RepoLeaseFencingToken: optionalInt[contract.Seq](r.RepoLeaseFencingToken),
			ResumedFrom:           optional[contract.UUID](r.ResumedFrom),
			CreatedAt:             contract.Timestamp(r.CreatedAt),
			StartedAt:             optional[contract.Timestamp](r.StartedAt),
			EndedAt:               optional[contract.Timestamp](r.EndedAt),
			RunningS:              int(r.RunningS),
			ResultSchema:          optional[contract.OutputContract](r.ResultSchema),
			RoutingKey:            optional[contract.StageOutcome](r.RoutingKey),
			TreeSHA:               optional[contract.GitSHA](r.TreeSha),
			Invocations:           []contract.Invocation{},
		}
		if r.FaroVersion.Valid && r.FaroCommit.Valid {
			rec.FaroBuild = &contract.FaroBuild{Version: r.FaroVersion.String, Commit: contract.GitSHA(r.FaroCommit.String)}
		}
		if r.AccountID.Valid {
			rec.Route = &contract.Route{
				AccountID:      contract.Key(r.AccountID.String),
				CLI:            contract.CLI(r.ResolvedCli.String),
				Model:          contract.Key(r.ResolvedModel.String),
				Effort:         contract.Effort(r.ResolvedEffort.String),
				Source:         contract.RouteSource(r.RouteSource.String),
				RequestedModel: optional[contract.Key](r.RequestedModel),
			}
		}
		capacity, err := storedObservation(r.BrokerRef, r.BrokerStatus, r.BrokerReason, r.BrokerVersion,
			r.BrokerSettled, r.BrokerWaitedMs, r.BrokerUsage)
		if err != nil {
			return nil, fmt.Errorf("engine: capacity of run %s: %w", r.ID, err)
		}
		rec.Capacity = capacity
		// Before the start report the reference is the adapter's own business; the
		// report records it on the run.
		if r.StartedAt.Valid && r.BrokerRef.Valid {
			ref, err := storedRef(r.BrokerRef.String)
			if err != nil {
				return nil, fmt.Errorf("engine: capacity of run %s: %w", r.ID, err)
			}
			rec.BrokerRef = &ref
		}
		if r.TranscriptPath.Valid {
			rec.Transcript = &contract.TranscriptRef{
				Path:        contract.AbsPath(r.TranscriptPath.String),
				SHA256:      contract.SHA256(r.TranscriptSha256.String),
				Bytes:       int(r.TranscriptBytes.Int64),
				OffsetStart: int(r.TranscriptOffsetStart.Int64),
				OffsetEnd:   int(r.TranscriptOffsetEnd.Int64),
			}
		}
		if r.NormalizedSha256.Valid {
			rec.NormalizedTranscript = &contract.NormalizedTranscriptRef{
				SHA256:     contract.SHA256(r.NormalizedSha256.String),
				Bytes:      int(r.NormalizedBytes.Int64),
				Normalizer: r.TranscriptNormalizer.String,
			}
		}
		if r.ResultJson.Valid {
			var body contract.StageRunRecordResult
			dec := json.NewDecoder(strings.NewReader(r.ResultJson.String))
			dec.UseNumber()
			if err := dec.Decode(&body); err != nil {
				return nil, fmt.Errorf("engine: run %s result: %w", r.ID, err)
			}
			rec.Result = &body
		}
		if r.OutputJson.Valid {
			var output contract.StageOutput
			if err := json.Unmarshal([]byte(r.OutputJson.String), &output); err != nil {
				return nil, fmt.Errorf("engine: run %s output: %w", r.ID, err)
			}
			rec.Output = &output
		}
		if r.PartialOutputJson.Valid {
			var partial contract.PartialOutput
			if err := json.Unmarshal([]byte(r.PartialOutputJson.String), &partial); err != nil {
				return nil, fmt.Errorf("engine: run %s partial output: %w", r.ID, err)
			}
			rec.PartialOutput = &partial
		}
		for _, i := range invocations {
			if i.StageRunID != r.ID {
				continue
			}
			// Only digests and sizes are stored; the raw stream paths follow from the run and n.
			stream := "runs/" + strings.ReplaceAll(r.ID, "-", "") + "/inv-" + strconv.FormatInt(i.N, 10)
			inv := contract.Invocation{
				N:             int(i.N),
				Kind:          contract.InvocationKind(i.Kind),
				SessionID:     optional[string](i.SessionID),
				StartedAt:     contract.Timestamp(i.StartedAt),
				EndedAt:       optional[contract.Timestamp](i.EndedAt),
				ExitCode:      optionalInt[contract.Int64](i.ExitCode),
				TerminalEvent: i.TerminalEvent == 1,
				ModelReported: optional[contract.Key](i.ModelReported),
				Usage: contract.Usage{
					InputTokens:      int(i.InputTokens),
					OutputTokens:     int(i.OutputTokens),
					CacheReadTokens:  int(i.CacheReadTokens),
					CacheWriteTokens: int(i.CacheWriteTokens),
					ReasoningTokens:  optionalInt[int](i.ReasoningTokens),
					CostUSD:          optional[contract.Decimal](i.CostUsd),
					Partial:          i.UsagePartial == 1,
				},
				Stdout: contract.FileRef{Path: contract.RelPath(stream + ".stdout"), SHA256: contract.SHA256(i.StdoutSha256), Bytes: int(i.StdoutBytes)},
				Stderr: contract.FileRef{Path: contract.RelPath(stream + ".stderr"), SHA256: contract.SHA256(i.StderrSha256), Bytes: int(i.StderrBytes)},

				ReportedTotalCostUSD: optional[contract.Decimal](i.ReportedTotalCostUsd),
			}
			rec.Invocations = append(rec.Invocations, inv)
		}
		// The broker history generation is always 0 and is never stored (INV-21).
		runs = append(runs, task.Run{Record: rec, Batch: contract.UUID(r.LandingBatch.String)})
	}
	return runs, nil
}

func (w *writer) loadGates(ctx context.Context, taskID string) ([]contract.GateRecord, error) {
	rows, err := w.q.TaskGates(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("engine: gates of %s: %w", taskID, err)
	}
	var gates []contract.GateRecord
	for _, g := range rows {
		gate := contract.GateRecord{
			ID:            contract.UUID(g.ID),
			TaskID:        contract.UUID(g.TaskID),
			StageRunID:    optional[contract.UUID](g.StageRunID),
			Kind:          contract.GateKind(g.Kind),
			State:         contract.GateState(g.State),
			Question:      g.Question,
			DefaultOption: contract.Key(g.DefaultOption),
			Deadline:      optional[contract.Timestamp](g.Deadline),
			OpenedAt:      contract.Timestamp(g.OpenedAt),
			ClosedAt:      optional[contract.Timestamp](g.ClosedAt),
		}
		if err := json.Unmarshal([]byte(g.OptionsJson), &gate.Options); err != nil {
			return nil, fmt.Errorf("engine: gate %s options: %w", g.ID, err)
		}
		if err := json.Unmarshal([]byte(g.ContextJson), &gate.Context); err != nil {
			return nil, fmt.Errorf("engine: gate %s context: %w", g.ID, err)
		}
		if err := json.Unmarshal([]byte(g.AllowedActorsJson), &gate.AllowedActors); err != nil {
			return nil, fmt.Errorf("engine: gate %s actors: %w", g.ID, err)
		}
		var notes []contract.Note
		if err := json.Unmarshal([]byte(g.NotesJson), &notes); err != nil {
			return nil, fmt.Errorf("engine: gate %s notes: %w", g.ID, err)
		}
		// An empty list loads as none, so a save never rewrites a gate nothing noted.
		if len(notes) > 0 {
			gate.Notes = notes
		}
		if g.AnswerOption.Valid {
			answer, err := w.loadAnswer(ctx, g.AnswerEventID.String)
			if err != nil {
				return nil, fmt.Errorf("engine: gate %s answer: %w", g.ID, err)
			}
			gate.Answer = &contract.Answer{
				Option:        contract.Key(g.AnswerOption.String),
				Actor:         contract.Actor{Kind: contract.ActorKind(g.AnswerActorKind.String), ID: g.AnswerActorID.String},
				Reason:        optional[contract.ReasonText](g.AnswerReason),
				ExtendBudgetS: answer.ExtendBudgetS,
				AnsweredAt:    contract.Timestamp(g.ClosedAt.String),
				EventID:       contract.UUID(g.AnswerEventID.String),
			}
		}
		gates = append(gates, gate)
	}
	return gates, nil
}

// loadAnswer reads the answering event: it alone keeps the budget extension.
func (w *writer) loadAnswer(ctx context.Context, eventID string) (contract.EventPayloadGateAnswered, error) {
	raw, err := w.q.EventPayload(ctx, eventID)
	if err != nil {
		return contract.EventPayloadGateAnswered{}, err
	}
	return decodeStored[contract.EventPayloadGateAnswered]("faro/event.v1#/$defs/payload/gate_answered", []byte(raw))
}

func (w *writer) switches(ctx context.Context, since string) ([]ops.Switch, error) {
	rows, err := w.q.SwitchRows(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("engine: switches: %w", err)
	}
	subjects, err := w.q.SwitchSubjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: switch subjects: %w", err)
	}
	subjectOf := make(map[string]string, len(subjects))
	for _, s := range subjects {
		subjectOf[s.ID] = s.Subject
	}
	out := make([]ops.Switch, 0, len(rows))
	for _, r := range rows {
		out = append(out, ops.Switch{
			ID:           contract.UUID(r.ID),
			Kind:         contract.SwitchKind(r.Kind),
			Subject:      subjectOf[r.ID],
			Value:        optionalInt[int](r.ValueInt),
			SetSeq:       contract.Seq(r.SetSeq),
			CreatedAt:    contract.Timestamp(r.CreatedAt),
			ExpiresAt:    optional[contract.Timestamp](r.ExpiresAt),
			SupersededAt: optional[contract.Timestamp](r.SupersededAt),
		})
	}
	return out, nil
}

// snapshot reads the whole scheduler input at now.
func (w *writer) snapshot(ctx context.Context, now contract.Timestamp) (queue.Snapshot, error) {
	snap := queue.Snapshot{
		Now: now, Config: w.cfg, Roles: w.roles, Models: w.models, Runs: map[contract.UUID]queue.Run{},
		CacheTrimActive: w.e.cacheTrim.Load(),
	}
	var err error
	if snap.Switches, err = w.switches(ctx, allSwitchHistory); err != nil {
		return queue.Snapshot{}, err
	}
	signedOut, err := w.signedOutAccounts(ctx)
	if err != nil {
		return queue.Snapshot{}, err
	}
	for _, a := range w.cfg.Routing.Accounts {
		if _, out := signedOut[a.ID]; out {
			snap.SignedOut = append(snap.SignedOut, a.ID)
		}
	}
	queued, err := w.q.QueuedTasks(ctx)
	if err != nil {
		return queue.Snapshot{}, fmt.Errorf("engine: queued tasks: %w", err)
	}
	shas := make([]string, len(queued))
	for i, t := range queued {
		shas[i] = t.WorkTypeSha256
	}
	decls, unreadable, err := w.declarationsByShas(ctx, distinctShas(shas))
	if err != nil {
		return queue.Snapshot{}, err
	}
	for _, t := range queued {
		// An unreadable declaration leaves its task out of the snapshot: the scheduler cannot place
		// it (a claim would fail loading it) and it must not stall every other task.
		if unreadable[t.WorkTypeSha256] != nil {
			continue
		}
		decl := decls[t.WorkTypeSha256]
		stage := graph.EntryOf(decl, contract.Tier(t.Tier))
		if t.CurrentStage.Valid {
			stage = contract.Key(t.CurrentStage.String)
		}
		snap.Queued = append(snap.Queued, queue.Task{
			ID:            contract.UUID(t.ID),
			EnqueueSeq:    contract.Seq(t.EnqueueSeq),
			EnqueuedAt:    contract.Timestamp(t.EnqueuedAt),
			PriorityClass: contract.PriorityClass(t.PriorityClass),
			WorkType:      decl.Name,
			Stage:         stage,
			Role:          contract.Key(t.Role.String),
			Tier:          contract.Tier(t.Tier),
			ModelDataUse:  optional[contract.DataUse](t.ModelDataUse),
		})
	}
	active, err := w.q.ActiveStageRuns(ctx)
	if err != nil {
		return queue.Snapshot{}, fmt.Errorf("engine: active stage runs: %w", err)
	}
	loaded := map[string]aggregate{}
	for _, row := range active {
		agg, ok := loaded[row.TaskID]
		if !ok {
			if agg, err = w.loadTask(ctx, row.TaskID); err != nil {
				return queue.Snapshot{}, err
			}
			loaded[row.TaskID] = agg
		}
		run, err := queueRun(w.cfg, agg, row)
		if err != nil {
			return queue.Snapshot{}, fmt.Errorf("engine: stage run %s: %w", row.ID, err)
		}
		if err := w.placeCheck(ctx, agg, &run, contract.UUID(row.ID)); err != nil {
			return queue.Snapshot{}, fmt.Errorf("engine: stage run %s: %w", row.ID, err)
		}
		snap.Runs[contract.UUID(row.ID)] = run
	}
	at, err := time.Parse(time.RFC3339Nano, string(now))
	if err != nil {
		return queue.Snapshot{}, fmt.Errorf("engine: snapshot time: %w", err)
	}
	book := w.book()
	snap.PlaceableNodes, snap.HostRoom = book.Placeable(at), book.HostRoom(at)
	gates, err := w.q.OpenGateDeadlines(ctx)
	if err != nil {
		return queue.Snapshot{}, fmt.Errorf("engine: gate deadlines: %w", err)
	}
	for _, g := range gates {
		snap.OpenGates = append(snap.OpenGates, queue.GateDeadline{
			ID:            contract.UUID(g.ID),
			TaskID:        contract.UUID(g.TaskID),
			Kind:          contract.GateKind(g.Kind),
			DefaultOption: contract.Key(g.DefaultOption),
			Deadline:      optional[contract.Timestamp](g.Deadline),
			OpenedSeq:     contract.Seq(g.OpenedSeq),
		})
	}
	return snap, nil
}

func queueRun(cfg contract.Config, agg aggregate, row store.ActiveStageRunsRow) (queue.Run, error) {
	if agg.state.Task == nil {
		return queue.Run{}, errors.New("owning task is missing")
	}
	var rec contract.StageRunRecord
	for _, r := range agg.state.Runs {
		if string(r.Record.ID) == row.ID {
			rec = r.Record
		}
	}
	var role contract.Key
	if rec.Role != nil {
		role = *rec.Role
	}
	owner := agg.state.Task.Record
	var request *contract.ModelRequest
	if stage, ok := agg.graph.Stage(rec.Stage); ok && rec.Kind == contract.StageKindExecute {
		request = task.RequestFor(owner.Spec, stage.Agent)
	}
	run := queue.Run{
		Task: queue.Task{
			ID:            owner.ID,
			EnqueueSeq:    agg.state.Task.EnqueueSeq,
			EnqueuedAt:    contract.Timestamp(agg.enqueuedAt),
			PriorityClass: owner.EffectivePriorityClass,
			WorkType:      owner.WorkType.Name,
			Stage:         rec.Stage,
			Role:          role,
			Tier:          owner.Spec.Tier,
			ModelDataUse:  owner.ModelDataUse,
			Model:         request,
		},
		Kind:       rec.Kind,
		State:      contract.ActiveStageRunState(rec.State),
		Attempt:    rec.Attempt,
		CreatedSeq: contract.Seq(row.CreatedSeq),
		CreatedAt:  rec.CreatedAt,
		Route:      rec.Route,
		RetryAfter: rec.RetryAfter,
		RepoID:     contract.Key(row.RepoLeaseRepoID.String),

		RequestPending: row.BrokerPending == 1,
		Batch:          contract.UUID(row.LandingBatch.String),
	}
	if rec.Capacity != nil {
		run.Capacity = &rec.Capacity.Status
	}
	switch rec.Kind {
	case contract.StageKindExecute:
		if rec.State == contract.StageRunStateWaiting && run.Route == nil {
			route, err := task.RetryRoute(agg.state, rec.ID)
			if err != nil {
				return queue.Run{}, err
			}
			run.Route = route
		}
		if rec.State == contract.StageRunStateWaiting && run.Route == nil {
			// A probe's account is its own: the pin keeps routing from choosing another.
			run.Route, _ = task.ProbeRoute(cfg, owner.Spec, owner.WorkType.Name, rec.Stage)
		}
		if rec.State == contract.StageRunStateWaiting && run.Route == nil {
			run.Avoid = task.LimitedAccounts(agg.state, rec.ID)
			run.Refused = task.RefusedCandidates(agg.state, rec.ID)
		}
	case contract.StageKindDeliver, contract.StageKindCheck, contract.StageKindIntegrate:
	case contract.StageKindHuman:
		return queue.Run{}, errors.New("a human stage has no run")
	default:
		return queue.Run{}, errors.New("unknown stage kind " + string(rec.Kind))
	}
	if run.Batch != "" {
		// A batch lands into its tasks' primary repo, which a merged check holds no lease on.
		for _, r := range owner.Spec.Repos {
			if r.Kind == contract.RepoKindPrimary {
				run.LandingRepo = r.RepoID
			}
		}
	}
	if run.RepoID == "" {
		stage, ok := agg.graph.Stage(rec.Stage)
		if !ok {
			return queue.Run{}, errors.New("stage not in graph")
		}
		repo, needed, err := task.RequiredRepoLease(stage, owner.Spec.Repos)
		if err != nil {
			return queue.Run{}, err
		}
		if needed {
			run.RepoID = repo
		}
	}
	return run, nil
}

func optional[T ~string](v sql.NullString) *T {
	if !v.Valid {
		return nil
	}
	out := T(v.String)
	return &out
}

func optionalInt[T ~int | ~int64](v sql.NullInt64) *T {
	if !v.Valid {
		return nil
	}
	out := T(v.Int64)
	return &out
}

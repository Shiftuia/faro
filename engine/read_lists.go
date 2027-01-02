package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// summaryRow is the stored form of one task summary, its pipeline, running_s and usage excepted:
// those come from a batched summaryTotals, attached once a page or the queue has read every row.
type summaryRow struct {
	id, title, workType, state, class, tier string
	seq                                     int64
	repo, stage, outcome, closedAt          sql.NullString
	archivedAt                              sql.NullString
	created, updated                        string
	// deliveryRef is the raw driver value of a coalesce(json_extract(...), ''): nil or a string,
	// empty meaning none, since a real delivery ref is never empty.
	deliveryRef                                                any
	gateID, gateKind, gateQuestion, gateOpenedAt, gateDeadline sql.NullString
	// gateStage is the stage of the gate's run, else the task's current one; empty for neither.
	gateStage string
}

func (r summaryRow) summary() contract.TaskSummary {
	out := contract.TaskSummary{
		ID: contract.UUID(r.id), Seq: contract.Seq(r.seq), Title: r.title, WorkType: contract.Key(r.workType),
		State: contract.TaskState(r.state), PriorityClass: contract.PriorityClass(r.class), Tier: contract.Tier(r.tier),
		PrimaryRepo: optional[contract.Key](r.repo), CurrentStage: optional[contract.Key](r.stage),
		OutcomeCode: optional[contract.OutcomeCode](r.outcome),
		CreatedAt:   contract.Timestamp(r.created), UpdatedAt: contract.Timestamp(r.updated),
		ClosedAt: optional[contract.Timestamp](r.closedAt), DeliveryRef: nonEmptyString(r.deliveryRef),
		ArchivedAt: optional[contract.Timestamp](r.archivedAt), Labels: []contract.TaskLabel{},
		Pipeline: []contract.PipelineNode{},
	}
	if r.gateID.Valid {
		out.OpenGate = &contract.TaskSummaryOpenGate{
			ID: contract.UUID(r.gateID.String), Kind: contract.GateKind(r.gateKind.String), Question: r.gateQuestion.String,
			OpenedAt: contract.Timestamp(r.gateOpenedAt.String), Deadline: optional[contract.Timestamp](r.gateDeadline),
			Stage: nonEmptyKey(r.gateStage),
		}
	}
	return out
}

// nonEmptyKey is key, nil when empty.
func nonEmptyKey(key string) *contract.Key {
	if key == "" {
		return nil
	}
	return (*contract.Key)(&key)
}

// nonEmptyString reads a driver value of unknown nullable type back as *string, nil for anything
// but a non-empty string.
func nonEmptyString(v any) *string {
	s, ok := v.(string)
	if !ok || s == "" {
		return nil
	}
	return &s
}

// TaskListQuery selects one page of the task list, newest first. Every filter is optional and they are ANDed.
type TaskListQuery struct {
	State *contract.TaskState
	// Repo is the primary repo; WorkType the pinned declaration's name.
	Repo     *contract.Key
	WorkType *contract.Key
	// Labels are labels the task carries, every one of them; AnyLabels, when given, labels it carries at least one of.
	Labels    []contract.TaskLabel
	AnyLabels []contract.TaskLabel
	// Words are the words of a text filter (TextWords); every one must be a word of the title or the brief.
	Words []string
	// IncludeArchived lists archived tasks too.
	IncludeArchived bool
	BeforeSeq       *contract.Seq
	Limit           int
	// Now is the read clock a live run's running_s runs to, and the document's computed_at.
	Now contract.Timestamp
}

// textBatch is how many candidates one text-filter statement reads.
const textBatch = 500

// TaskList reads one keyset page of task summaries from a single snapshot. The
// cursor names the last task of the page and is set only while older ones remain.
func TaskList(ctx context.Context, db *sql.DB, query TaskListQuery) (contract.TaskList, error) {
	out := contract.TaskList{Schema: "faro.api.v1.task_list", ComputedAt: query.Now, Items: []contract.TaskSummary{}}
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := &writer{q: store.New(tx)}
		rows, err := w.listRows(ctx, query)
		if err != nil {
			return err
		}
		if len(rows) > query.Limit {
			rows = rows[:query.Limit]
			last := contract.Seq(rows[len(rows)-1].Seq)
			out.NextBeforeSeq = &last
		}
		refs := make([]taskRef, len(rows))
		for i, r := range rows {
			refs[i] = taskRef{id: r.ID, sha: r.WorkTypeSha256}
		}
		totals, err := w.summaryTotalsFor(ctx, refs, query.Now)
		if err != nil {
			return err
		}
		labels, err := w.labelsFor(ctx, refs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			s := summaryRow{
				id: r.ID, seq: r.Seq, title: r.Title, workType: r.WorkType, state: r.State, class: r.PriorityClass,
				tier: r.Tier, repo: r.PrimaryRepo, stage: r.CurrentStage, outcome: r.OutcomeCode, created: r.CreatedAt,
				updated: r.UpdatedAt, closedAt: r.ClosedAt, archivedAt: r.ArchivedAt, deliveryRef: r.DeliveryRef, gateID: r.OpenGateID,
				gateKind: r.OpenGateKind, gateQuestion: r.OpenGateQuestion, gateOpenedAt: r.OpenGateOpenedAt,
				gateDeadline: r.OpenGateDeadline, gateStage: r.OpenGateStage,
			}.summary()
			t := totals[r.ID]
			s.Pipeline, s.PipelineUnavailable, s.RunningS, s.Usage = t.pipeline, t.unavailable, t.runningS, t.usage
			s.Labels = labels[r.ID]
			out.Items = append(out.Items, s)
		}
		return nil
	})
	if err != nil {
		return contract.TaskList{}, fmt.Errorf("engine: task list: %w", err)
	}
	return out, nil
}

// TaskStates is every task state. A list read walks one state at a time, so a state missing here is never listed.
var TaskStates = []contract.TaskState{
	contract.TaskStateBacklog, contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked,
	contract.TaskStateDone, contract.TaskStateCancelled,
}

// listRows reads the page's rows, one more than the limit so the caller sees whether older ones remain. Each state
// is its own walk of the (state, seq) index, so a page costs no more as other states' history grows: without a
// state filter the walks of every state are merged, newest first.
func (w *writer) listRows(ctx context.Context, query TaskListQuery) ([]store.ListTasksRow, error) {
	params := store.ListTasksParams{MaxRows: int64(query.Limit) + 1, BeforeSeq: math.MaxInt64}
	if query.Repo != nil {
		params.Repo = sql.NullString{String: string(*query.Repo), Valid: true}
	}
	var err error
	if params.Labels, err = labelArray(query.Labels); err != nil {
		return nil, err
	}
	if params.AnyLabels, err = labelArray(query.AnyLabels); err != nil {
		return nil, err
	}
	if query.WorkType != nil {
		params.WorkType = sql.NullString{String: string(*query.WorkType), Valid: true}
	}
	if query.IncludeArchived {
		params.IncludeArchived = 1
	}
	if query.BeforeSeq != nil {
		params.BeforeSeq = int64(*query.BeforeSeq)
	}
	states := TaskStates
	if query.State != nil {
		states = []contract.TaskState{*query.State}
	}
	var rows []store.ListTasksRow
	for _, state := range states {
		params.State = string(state)
		page, err := w.stateRows(ctx, params, query.Words)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
	}
	slices.SortFunc(rows, func(a, b store.ListTasksRow) int { return cmp.Compare(b.Seq, a.Seq) })
	return rows[:min(len(rows), int(params.MaxRows))], nil
}

// labelArray is a label filter as the list statements take it: a JSON array, NULL when no label is asked for.
func labelArray(labels []contract.TaskLabel) (sql.NullString, error) {
	if len(labels) == 0 {
		return sql.NullString{}, nil
	}
	raw, err := json.Marshal(labels)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("engine: label filter: %w", err)
	}
	return sql.NullString{String: string(raw), Valid: true}, nil
}

// stateRows reads one state's newest rows. A text filter first picks the tasks whose words match, in Go, and the
// rows are read for those.
func (w *writer) stateRows(ctx context.Context, params store.ListTasksParams, words []string) ([]store.ListTasksRow, error) {
	if len(words) > 0 {
		seqs, err := w.matchingSeqs(ctx, params, words)
		if err != nil || len(seqs) == 0 {
			return nil, err
		}
		raw, err := json.Marshal(seqs)
		if err != nil {
			return nil, fmt.Errorf("engine: matched seqs: %w", err)
		}
		params.Seqs = sql.NullString{String: string(raw), Valid: true}
	}
	return w.q.ListTasks(ctx, params)
}

// matchingSeqs reads candidates newest first, in statements of textBatch, until params.MaxRows of them match.
func (w *writer) matchingSeqs(ctx context.Context, params store.ListTasksParams, words []string) ([]int64, error) {
	seqs := []int64{}
	candidates := store.ListTaskTextsParams{
		State: params.State, Repo: params.Repo, WorkType: params.WorkType, Labels: params.Labels,
		AnyLabels:       params.AnyLabels,
		IncludeArchived: params.IncludeArchived, BeforeSeq: params.BeforeSeq, MaxRows: textBatch,
	}
	for {
		rows, err := w.q.ListTaskTexts(ctx, candidates)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if containsWords(words, r.Title, r.Brief) {
				seqs = append(seqs, r.Seq)
				if int64(len(seqs)) == params.MaxRows {
					return seqs, nil
				}
			}
		}
		if len(rows) < textBatch {
			return seqs, nil
		}
		candidates.BeforeSeq = rows[len(rows)-1].Seq
	}
}

// labelsFor reads the labels of the listed tasks in one statement: every task has an array, ascending.
func (w *writer) labelsFor(ctx context.Context, tasks []taskRef) (map[string][]contract.TaskLabel, error) {
	out := make(map[string][]contract.TaskLabel, len(tasks))
	if len(tasks) == 0 {
		return out, nil
	}
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.id
		out[t.id] = []contract.TaskLabel{}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("engine: label task ids: %w", err)
	}
	rows, err := w.q.LabelsForTasks(ctx, string(raw))
	if err != nil {
		return nil, fmt.Errorf("engine: labels: %w", err)
	}
	for _, r := range rows {
		out[r.TaskID] = append(out[r.TaskID], contract.TaskLabel(r.Label))
	}
	return out, nil
}

// Queue reads the queued tasks in scheduling order and every active run, with the
// waits of the one evaluator that also schedules, from a single snapshot.
func Queue(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	now contract.Timestamp,
	live Live,
) (contract.Queue, error) {
	out := contract.Queue{
		Schema: "faro.api.v1.queue", ComputedAt: now,
		Tasks: []contract.QueueTasksElem{}, StageRuns: []contract.QueueStageRunsElem{},
	}
	skills, err := live.skills(ctx)
	if err != nil {
		return contract.Queue{}, err
	}
	err = store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx).with(skills)
		w.live, w.models = live, live.Catalog
		snapshot, err := w.snapshot(ctx, now)
		if err != nil {
			return err
		}
		_, waits, err := queue.Evaluate(snapshot)
		if err != nil {
			return err
		}
		if out.Tasks, err = w.queuedTasks(ctx, now, waits); err != nil {
			return err
		}
		if out.StageRuns, err = w.activeRuns(ctx, waits); err != nil {
			return err
		}
		if out.Landings, err = w.queueLandings(ctx, snapshot); err != nil {
			return err
		}
		if out.Accounts, err = w.queueAccounts(ctx, now, snapshot); err != nil {
			return err
		}
		entries, err := w.switchEntries(ctx)
		queueSwitches(&out, entries)
		return err
	})
	if err != nil {
		return contract.Queue{}, fmt.Errorf("engine: queue: %w", err)
	}
	return out, nil
}

type queuedRow struct {
	summary    contract.TaskSummary
	class      contract.PriorityClass
	enqueueSeq int64
}

func (w *writer) queuedTasks(ctx context.Context, now contract.Timestamp, waits queue.WaitMap) ([]contract.QueueTasksElem, error) {
	rows, err := w.q.QueuedSummaries(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]taskRef, len(rows))
	for i, r := range rows {
		refs[i] = taskRef{id: r.ID, sha: r.WorkTypeSha256}
	}
	totals, err := w.summaryTotalsFor(ctx, refs, now)
	if err != nil {
		return nil, err
	}
	labels, err := w.labelsFor(ctx, refs)
	if err != nil {
		return nil, err
	}
	ordered := make([]queuedRow, 0, len(rows))
	for _, r := range rows {
		class, err := queue.EffectivePriority(contract.PriorityClass(r.PriorityClass), contract.Timestamp(r.EnqueuedAt),
			now, w.cfg.Limits.AgingS)
		if err != nil {
			return nil, err
		}
		summary := summaryRow{
			id: r.ID, seq: r.Seq, title: r.Title, workType: r.WorkType, state: r.State, class: r.PriorityClass,
			tier: r.Tier, repo: r.PrimaryRepo, stage: r.CurrentStage, outcome: r.OutcomeCode, created: r.CreatedAt,
			updated: r.UpdatedAt, closedAt: r.ClosedAt, archivedAt: r.ArchivedAt, deliveryRef: r.DeliveryRef, gateID: r.OpenGateID,
			gateKind: r.OpenGateKind, gateQuestion: r.OpenGateQuestion, gateOpenedAt: r.OpenGateOpenedAt,
			gateDeadline: r.OpenGateDeadline, gateStage: r.OpenGateStage,
		}.summary()
		t := totals[r.ID]
		summary.Pipeline, summary.PipelineUnavailable, summary.RunningS, summary.Usage = t.pipeline, t.unavailable, t.runningS, t.usage
		summary.Labels = labels[r.ID]
		ordered = append(ordered, queuedRow{class: class, enqueueSeq: r.EnqueueSeq, summary: summary})
	}
	slices.SortStableFunc(ordered, func(a, b queuedRow) int {
		if c := strings.Compare(string(a.class), string(b.class)); c != 0 {
			return c
		}
		switch {
		case a.enqueueSeq < b.enqueueSeq:
			return -1
		case a.enqueueSeq > b.enqueueSeq:
			return 1
		}
		return 0
	})
	out := make([]contract.QueueTasksElem, 0, len(ordered))
	for i, r := range ordered {
		out = append(out, contract.QueueTasksElem{
			Task: r.summary, Position: i + 1, Waits: append([]contract.Wait{}, waits[r.summary.ID]...),
		})
	}
	return out, nil
}

func (w *writer) activeRuns(ctx context.Context, waits queue.WaitMap) ([]contract.QueueStageRunsElem, error) {
	rows, err := w.q.QueueRuns(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]contract.QueueStageRunsElem, 0, len(rows))
	loaded := map[string]aggregate{}
	for _, row := range rows {
		agg, ok := loaded[row.TaskID]
		if !ok {
			if agg, err = w.loadTask(ctx, row.TaskID); err != nil {
				return nil, err
			}
			loaded[row.TaskID] = agg
		}
		var rec contract.StageRunRecord
		found := false
		for _, r := range agg.state.Runs {
			if string(r.Record.ID) == row.ID {
				rec, found = r.Record, true
			}
		}
		if !found {
			return nil, errors.New("engine: an active run is not of its task")
		}
		rec, err = withUsage(rec)
		if err != nil {
			return nil, err
		}
		since := rec.CreatedAt
		if rec.StartedAt != nil {
			since = *rec.StartedAt
		}
		out = append(out, contract.QueueStageRunsElem{
			StageRunID: rec.ID, TaskID: rec.TaskID, Title: row.Title, Stage: rec.Stage, Kind: rec.Kind,
			State: contract.ActiveStageRunState(rec.State), Since: since, RunningS: rec.RunningS, Route: rec.Route,
			BrokerRef: rec.BrokerRef, UsageSoFar: rec.Usage, Waits: w.liveWaits(ctx, waits[rec.ID], rec),
		})
	}
	return out, nil
}

// queueAccounts reads every configured account in config order, with the
// runs holding it, its exact usage over the last 24 h and 7 d, and the usage
// windows of its latest ended run that reported any.
func (w *writer) queueAccounts(ctx context.Context, now contract.Timestamp, snapshot queue.Snapshot) ([]contract.QueueAccount, error) {
	parsed, err := time.Parse(time.RFC3339Nano, string(now))
	if err != nil {
		return nil, fmt.Errorf("engine: queue accounts time: %w", err)
	}
	since24h := parsed.Add(-24 * time.Hour).UTC().Format(canonicalUTCLayout)
	since7d := parsed.Add(-7 * 24 * time.Hour).UTC().Format(canonicalUTCLayout)
	usage24h, usage7d, err := w.accountUsage(ctx, since24h, since7d, now)
	if err != nil {
		return nil, err
	}
	windows, err := w.accountWindows(ctx)
	if err != nil {
		return nil, err
	}
	holders := accountHolders(snapshot)
	out := make([]contract.QueueAccount, 0, len(w.cfg.Routing.Accounts))
	for _, a := range w.cfg.Routing.Accounts {
		u24, err := usage24h[a.ID].orZero()
		if err != nil {
			return nil, err
		}
		u7, err := usage7d[a.ID].orZero()
		if err != nil {
			return nil, err
		}
		acc := contract.QueueAccount{
			AccountID: a.ID, CLI: a.CLI, Enabled: a.Enabled, MaxConcurrent: a.MaxConcurrent,
			ActiveRuns: holders[a.ID], Usage24H: u24, Usage7D: u7, Windows: []contract.LimitWindow{},
		}
		if w, ok := windows[a.ID]; ok {
			acc.Windows, acc.WindowsObservedAt, acc.WindowsStageRunID = w.windows, &w.endedAt, &w.runID
		}
		out = append(out, acc)
	}
	return out, nil
}

// accountHolders counts the active (non-waiting) execute runs routed to each
// account: the holders an account_busy wait would name.
func accountHolders(snapshot queue.Snapshot) map[contract.Key]int {
	out := map[contract.Key]int{}
	for _, run := range snapshot.Runs {
		if run.State == contract.ActiveStageRunStateWaiting || run.Kind != contract.StageKindExecute || run.Route == nil {
			continue
		}
		out[run.Route.AccountID]++
	}
	return out
}

// accountUsage sums the usage of every account-routed invocation that ended
// in the 7-day window exactly in Go (decimal literals, not floats), the 24 h
// sum over the invocations of that same set whose end also falls in the
// shorter window.
func (w *writer) accountUsage(
	ctx context.Context, since24h, since7d string, computedAt contract.Timestamp,
) (usage24h, usage7d map[contract.Key]*usageSum, err error) {
	rows, err := w.q.AccountInvocationUsage(ctx, store.AccountInvocationUsageParams{Since7d: since7d, ComputedAt: string(computedAt)})
	if err != nil {
		return nil, nil, fmt.Errorf("engine: account invocation usage: %w", err)
	}
	usage24h, usage7d = map[contract.Key]*usageSum{}, map[contract.Key]*usageSum{}
	for _, r := range rows {
		if !r.AccountID.Valid {
			continue
		}
		acct := contract.Key(r.AccountID.String)
		usage := contract.Usage{
			InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens),
			CacheReadTokens: int(r.CacheReadTokens), CacheWriteTokens: int(r.CacheWriteTokens),
			ReasoningTokens: optionalInt[int](r.ReasoningTokens), CostUSD: optional[contract.Decimal](r.CostUsd),
			Partial: r.UsagePartial == 1,
		}
		if usage7d[acct] == nil {
			usage7d[acct] = &usageSum{}
		}
		if err := usage7d[acct].add(usage); err != nil {
			return nil, nil, err
		}
		if !r.EndedAt.Valid || r.EndedAt.String < since24h {
			continue
		}
		if usage24h[acct] == nil {
			usage24h[acct] = &usageSum{}
		}
		if err := usage24h[acct].add(usage); err != nil {
			return nil, nil, err
		}
	}
	return usage24h, usage7d, nil
}

// orZero reports the sum's usage, zero with cost 0 for an account no
// invocation of the window matched.
func (s *usageSum) orZero() (contract.Usage, error) {
	if s == nil {
		zero := contract.Decimal("0")
		return contract.Usage{CostUSD: &zero}, nil
	}
	return s.usage()
}

// accountWindow is one account's latest reported usage windows.
type accountWindow struct {
	windows []contract.LimitWindow
	endedAt contract.Timestamp
	runID   contract.UUID
}

// accountWindows reads each configured account's latest ended run, by
// created_seq, that reported any usage windows.
func (w *writer) accountWindows(ctx context.Context) (map[contract.Key]accountWindow, error) {
	out := make(map[contract.Key]accountWindow, len(w.cfg.Routing.Accounts))
	for _, a := range w.cfg.Routing.Accounts {
		r, err := w.q.AccountLatestWindow(ctx, string(a.ID))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("engine: account latest windows: %w", err)
		}
		if !r.EndedAt.Valid || !r.LimitWindowsJson.Valid {
			continue
		}
		var windows []contract.LimitWindow
		if err := json.Unmarshal([]byte(r.LimitWindowsJson.String), &windows); err != nil {
			return nil, fmt.Errorf("engine: account %s windows: %w", a.ID, err)
		}
		out[a.ID] = accountWindow{
			windows: windows, endedAt: contract.Timestamp(r.EndedAt.String), runID: contract.UUID(r.ID),
		}
	}
	return out, nil
}

// EventsQuery selects one page of the event log in seq order.
type EventsQuery struct {
	Since int64
	Task  *contract.UUID
	// NotifyRef keeps the events of tasks carrying exactly this notify_ref.
	NotifyRef *contract.NotifyRef
	Limit     int
}

// eventsPageBytes is what the items of one events page may take of a read
// answer, the rest being left to the envelope.
const eventsPageBytes = decode.MaxReadAnswerBytes - 1024

// Events reads the events after a seq from a single snapshot. A page ends at its
// limit, or earlier where one more event would not fit a read answer. A reader
// polls with the page's last_seq, so nothing is skipped or repeated.
func Events(ctx context.Context, db *sql.DB, query EventsQuery) (contract.EventsPage, error) {
	out := contract.EventsPage{Schema: "faro.api.v1.events_page", Items: []contract.EventRecord{}}
	if query.NotifyRef != nil && !task.ValidNotifyRef(*query.NotifyRef) {
		return contract.EventsPage{}, &Refusal{Code: contract.ErrorCodeSchemaInvalid, Detail: "notify_ref is 1 to 256 printable characters"}
	}
	params := store.EventsSinceParams{
		Since: query.Since, MaxRows: int64(query.Limit), TaskID: nullable(query.Task), NotifyRef: nullable(query.NotifyRef),
	}
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		rows, err := store.New(tx).EventsSince(ctx, params)
		if err != nil {
			return err
		}
		size := 0
		for _, r := range rows {
			dec := json.NewDecoder(strings.NewReader(r.PayloadJson))
			dec.UseNumber()
			var payload contract.EventRecordPayload
			if err := dec.Decode(&payload); err != nil {
				return fmt.Errorf("event %d payload: %w", r.Seq, err)
			}
			record := contract.EventRecord{
				Schema: "faro.event.v1", ID: contract.UUID(r.ID), Seq: contract.Seq(r.Seq), Ts: contract.Timestamp(r.Ts),
				Kind: contract.EventKind(r.Kind), TaskID: optional[contract.UUID](r.TaskID),
				StageRunID:  optional[contract.UUID](r.StageRunID),
				Actor:       contract.Actor{Kind: contract.ActorKind(r.ActorKind), ID: r.ActorID},
				CausationID: optional[contract.UUID](r.CausationID), CausationKind: optional[contract.EventRecordCausationKind](r.CausationKind),
				CausationAttempt: optionalInt[int](r.CausationAttempt), IdempotencyKey: optional[contract.IdempotencyKey](r.IdempotencyKey),
				Payload: payload,
			}
			if r.NotifyRef != "" {
				ref := contract.NotifyRef(r.NotifyRef)
				record.NotifyRef = &ref
			}
			encoded, err := json.Marshal(record)
			if err != nil {
				return fmt.Errorf("event %d: %w", r.Seq, err)
			}
			// One byte more for the separating comma. The first event is always taken:
			// an empty page would read as the end of the log.
			if size += len(encoded) + 1; size > eventsPageBytes && len(out.Items) > 0 {
				break
			}
			out.Items = append(out.Items, record)
		}
		return nil
	})
	if err != nil {
		return contract.EventsPage{}, fmt.Errorf("engine: events: %w", err)
	}
	if n := len(out.Items); n > 0 {
		last := out.Items[n-1].Seq
		out.LastSeq = &last
	}
	return out, nil
}

// HostFacts are the health facts only the daemon knows.
type HostFacts struct {
	Revision    contract.GitSHA
	Broker      contract.HealthBroker
	Runners     []contract.HealthRunnersElem
	Disk        contract.HealthDisk
	Config      contract.HealthConfig
	EngineLagMs int
}

// Health reads the database facts from a single snapshot and combines them with
// the host's. Any open alert makes the report yellow; a database of another
// schema, or a broker that is unreachable or incompatible, makes it red.
func Health(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	now contract.Timestamp,
	host HostFacts,
) (contract.Health, error) {
	parsed, err := time.Parse(time.RFC3339Nano, string(now))
	if err != nil {
		return contract.Health{}, fmt.Errorf("engine: health time: %w", err)
	}
	dayAgo := parsed.Add(-24 * time.Hour).UTC().Format(canonicalUTCLayout)
	out := contract.Health{
		Schema: "faro.api.v1.health", CheckedAt: now, Revision: host.Revision, Broker: host.Broker,
		Runners: append([]contract.HealthRunnersElem{}, host.Runners...), Disk: host.Disk, Config: host.Config,
		OpenAlerts: []contract.HealthOpenAlertsElem{},
	}
	out.Engine.LagMs = host.EngineLagMs
	err = store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx)
		version, matches, err := store.SchemaVersion(ctx, tx)
		if err != nil {
			return err
		}
		counts, err := w.q.HealthCounts(ctx, string(now), dayAgo)
		if err != nil {
			return err
		}
		out.DB = contract.HealthDB{Ok: matches, SchemaVersion: version, EventCount: int(counts.EventCount)}
		if last, ok := counts.LastSeq.(int64); ok {
			seq := contract.Seq(last)
			out.DB.LastSeq = &seq
		}
		out.BrokerWarnings24H = int(counts.BrokerWarnings24h)
		out.RunningRuns = int(counts.RunningRuns)
		out.Engine.OutboxDue = int(counts.OutboxDue)
		if oldest, ok := counts.OutboxOldestDueAt.(string); ok {
			since, err := time.Parse(time.RFC3339Nano, oldest)
			if err != nil {
				return fmt.Errorf("oldest due outbox row: %w", err)
			}
			age := max(int(parsed.Sub(since)/time.Second), 0)
			out.Engine.OutboxOldestDueS = &age
		}
		next, err := w.q.NextDeadline(ctx, string(now))
		if err != nil {
			return err
		}
		out.Engine.NextDeadlineAt = optional[contract.Timestamp](next)
		if out.Switches, err = w.effectiveSwitches(ctx); err != nil {
			return err
		}
		if out.WorkTypes, err = w.appliedWorkTypes(ctx); err != nil {
			return err
		}
		alerts, err := w.q.OpenAlerts(ctx)
		if err != nil {
			return err
		}
		for _, a := range alerts {
			alert := contract.HealthOpenAlertsElem{
				ID: contract.UUID(a.ID), Kind: contract.AlertKind(a.Kind), Subject: a.Subject,
				Severity: contract.HealthOpenAlertsElemSeverity(a.Severity), RaisedAt: contract.Timestamp(a.RaisedAt),
			}
			if a.Detail != "" {
				alert.Detail = &a.Detail
			}
			out.OpenAlerts = append(out.OpenAlerts, alert)
		}
		kinds, err := w.q.LastMaintenance(ctx)
		if err != nil {
			return err
		}
		for _, k := range kinds {
			at := contract.Timestamp(k.At)
			switch k.Kind {
			case "gc":
				out.Maintenance.LastGCAt = &at
			case "backup":
				out.Maintenance.LastBackupAt = &at
			}
		}
		backlog, err := w.q.NotificationBacklog(ctx)
		if err != nil {
			return err
		}
		out.Notifications.Pending = int(backlog.Pending)
		if oldest, ok := backlog.OldestCreatedAt.(string); ok {
			since, err := time.Parse(time.RFC3339Nano, oldest)
			if err != nil {
				return fmt.Errorf("oldest pending send_notification row: %w", err)
			}
			age := max(int(parsed.Sub(since)/time.Second), 0)
			out.Notifications.OldestPendingS = &age
		}
		last, err := w.q.LastNotificationResult(ctx)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case last.Ok == 0:
			out.Notifications.LastError = &contract.HealthNotificationsLastError{
				At: contract.Timestamp(last.At), Code: contract.HealthNotificationsLastErrorCode(last.Code),
			}
		}
		return nil
	})
	if err != nil {
		return contract.Health{}, fmt.Errorf("engine: health: %w", err)
	}
	out.Status = contract.HealthStatusGreen
	switch {
	case !out.DB.Ok || !host.Broker.Reachable || !host.Broker.Compatible:
		out.Status = contract.HealthStatusRed
	case len(out.OpenAlerts) > 0:
		out.Status = contract.HealthStatusYellow
	}
	return out, nil
}

// appliedWorkTypes lists every work type of the latest config.applied, by name, sorted by name: a
// preview's status and gaps are read from its stored declaration like any other.
func (w *writer) appliedWorkTypes(ctx context.Context) ([]contract.HealthWorkTypesElem, error) {
	applied, err := w.appliedTypes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]contract.HealthWorkTypesElem, 0, len(applied))
	for _, a := range applied {
		out = append(out, contract.HealthWorkTypesElem{
			Name: a.decl.Name, Version: a.decl.Version,
			Status: contract.HealthWorkTypesElemStatus(a.decl.Status), Gaps: a.decl.Gaps,
		})
	}
	slices.SortFunc(out, func(a, b contract.HealthWorkTypesElem) int { return strings.Compare(string(a.Name), string(b.Name)) })
	return out, nil
}

// appliedRefs are the pins of the work types the latest config.applied names.
func (w *writer) appliedRefs(ctx context.Context) ([]contract.WorkTypeRef, error) {
	raw, err := w.q.LatestConfigApplied(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: applied config: %w", err)
	}
	var applied struct {
		WorkTypes []contract.WorkTypeRef `json:"work_types"`
	}
	if err := json.Unmarshal([]byte(raw), &applied); err != nil {
		return nil, fmt.Errorf("engine: applied config: %w", err)
	}
	return applied.WorkTypes, nil
}

// effectiveSwitches is the pause, the drain (pause level 1) and slot count the scheduler works with.
func (w *writer) effectiveSwitches(ctx context.Context) (contract.HealthSwitches, error) {
	rows, err := w.switches(ctx, activeSwitchesOnly)
	if err != nil {
		return contract.HealthSwitches{}, err
	}
	out := contract.HealthSwitches{AgentSlots: w.cfg.Limits.AgentSlots}
	for _, s := range rows {
		if s.SupersededAt != nil || s.Value == nil {
			continue
		}
		switch s.Kind {
		case contract.SwitchKindPause:
			out.Paused = *s.Value >= 1
			out.Draining = *s.Value == 1
		case contract.SwitchKindAgentSlots:
			out.AgentSlots = *s.Value
		case contract.SwitchKindAccountOff, contract.SwitchKindCLIOff:
			// Not part of the health report; GET /v1/switches and the queue carry them.
		}
	}
	return out, nil
}

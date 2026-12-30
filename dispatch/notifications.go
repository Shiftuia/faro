package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/notify"
	"github.com/Shiftuia/faro/store"
)

// Notifier sends one rendered message through a chat tool and returns the
// adapter's reference to it, or a *notify.Failure naming why it could not.
type Notifier interface {
	Send(ctx context.Context, m notify.Message) (string, error)
}

// NotifyWriter is the writer port Notifications claims attempts and submits
// their outcome through; *engine.Engine satisfies it.
type NotifyWriter interface {
	ClaimCommandAttempt(ctx context.Context, id string, seen int64, now string) (int64, error)
	Submit(ctx context.Context, input contract.EventRecord) error
	// WatchChatSignals records what only the chat sink takes, the day's digest and the
	// no_runnable_account alert, before each pass reads its due rows.
	WatchChatSignals(ctx context.Context) error
}

// notificationsActor names the process that renders and sends notifications,
// distinct from the worker that reports stage runs.
var notificationsActor = contract.Actor{Kind: contract.ActorKindSystem, ID: "engine"}

// Sinks is the Notifier adapters a notification may go through: the chat
// sink and the optional agent sink.
type Sinks struct {
	Chat, Agent Notifier
}

// Notifications sends due send_notification commands one at a time in seq
// order, per sink, side by side across sinks so one's hung send never holds
// another's: claim through the writer, send, then submit the
// command.finished (INV-16), so a crash after the claim but before the
// record sends the message again (X-54 residual).
type Notifications struct {
	db    *sql.DB
	w     NotifyWriter
	sinks Sinks
	cfg   contract.Config
	now   func() time.Time
}

// NewNotifications builds Notifications over db, claiming and recording
// through w and sending through sinks.
func NewNotifications(db *sql.DB, w NotifyWriter, sinks Sinks, cfg contract.Config, now func() time.Time) *Notifications {
	return &Notifications{db: db, w: w, sinks: sinks, cfg: cfg, now: now}
}

// notifierFor is the Notifier a row's own sink picks, never its target: the
// agent sink for "agent", the chat sink for "chat" or absent (a row queued
// before sinks).
func (s *Notifications) notifierFor(kind contract.NotificationSink) Notifier {
	if kind == contract.NotificationSinkAgent {
		return s.sinks.Agent
	}
	return s.sinks.Chat
}

// sinkKindsServed are every sink Serve runs its own loop for, whether or not
// it is configured: a row naming an unconfigured sink still needs its
// failed(rejected) recorded.
var sinkKindsServed = []contract.NotificationSink{contract.NotificationSinkChat, contract.NotificationSinkAgent}

// queuedNotification is one due send_notification row with its decoded payload.
type queuedNotification struct {
	id       string
	taskID   sql.NullString
	attempts int64
	payload  contract.CommandPayloadSendNotification
}

// sinkOf is the sink a queued row was built for: its own payload field, or
// chat for a row queued before sinks existed.
func sinkOf(payload contract.CommandPayloadSendNotification) contract.NotificationSink {
	if payload.Sink == nil {
		return contract.NotificationSinkChat
	}
	return *payload.Sink
}

// canonicalNow is the wire and parsed forms of the dispatcher's own clock,
// read fresh at the call site: a claim and the command.finished it leads to
// each read it at the moment they happen, never a pass's start.
func (s *Notifications) canonicalNow() (string, time.Time, error) {
	wire, err := store.CanonicalTS(s.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return "", time.Time{}, err
	}
	parsed, err := time.Parse(time.RFC3339Nano, wire)
	if err != nil {
		return "", time.Time{}, err
	}
	return wire, parsed, nil
}

// due reads every due send_notification row and the per-target, per-template
// last-sent times, both fresh: rows are read in full before any claim, so no
// read holds a connection the writer needs.
func (s *Notifications) due(ctx context.Context, q *store.Queries) ([]queuedNotification, map[string]map[string]time.Time, error) {
	now, parsed, err := s.canonicalNow()
	if err != nil {
		return nil, nil, err
	}
	rows, err := q.DueNotifications(ctx, now)
	if err != nil {
		return nil, nil, fmt.Errorf("dispatch: due notifications: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil, nil // nothing to rate-limit: the idle pass reads no sends
	}
	// A send older than the interval holds nothing, so only the interval's window is read.
	window := time.Duration(s.cfg.Notify.PerKindMinIntervalS) * time.Second
	sentAt, err := q.LastSentNotificationAt(ctx, parsed.Add(-window).Format(time.RFC3339Nano))
	if err != nil {
		return nil, nil, fmt.Errorf("dispatch: last sent notifications: %w", err)
	}
	lastSent := make(map[string]map[string]time.Time, len(sentAt))
	for _, r := range sentAt {
		at, err := time.Parse(time.RFC3339Nano, r.At)
		if err != nil {
			return nil, nil, fmt.Errorf("dispatch: last sent %s/%s: %w", r.Target, r.Template, err)
		}
		if lastSent[r.Target] == nil {
			lastSent[r.Target] = map[string]time.Time{}
		}
		lastSent[r.Target][r.Template] = at
	}
	queued := make([]queuedNotification, 0, len(rows))
	for _, row := range rows {
		decoded, err := decode.Decode("faro/command.v1#/$defs/payload/send_notification", []byte(row.PayloadJson))
		if err != nil {
			return nil, nil, fmt.Errorf("dispatch: command %s payload: %w", row.ID, err)
		}
		payload := *decoded.(*contract.CommandPayloadSendNotification)
		queued = append(queued, queuedNotification{id: row.ID, taskID: row.TaskID, attempts: row.Attempts, payload: payload})
	}
	return queued, lastSent, nil
}

// Once claims and sends every due send_notification row, grouped by the sink
// each was built for and run one sink at a time, every sink's goroutine side
// by side with every other's, each over its own copy of lastSent so no two
// goroutines ever hold the same map value (Serve's own per-sink read gives
// it the same ownership). Once returns only once every sink's due rows, read
// once at the start of this call, are handled.
func (s *Notifications) Once(ctx context.Context) error {
	q := store.New(s.db)
	watchErr := s.w.WatchChatSignals(ctx)
	queued, lastSent, err := s.due(ctx, q)
	if err != nil {
		return err
	}
	byKind := map[contract.NotificationSink][]queuedNotification{}
	var order []contract.NotificationSink
	for _, row := range queued {
		kind := sinkOf(row.payload)
		if _, ok := byKind[kind]; !ok {
			order = append(order, kind)
		}
		byKind[kind] = append(byKind[kind], row)
	}
	errs := make([]error, len(order))
	var wg sync.WaitGroup
	for i, kind := range order {
		wg.Add(1)
		go func(i int, kind contract.NotificationSink, rows []queuedNotification) {
			defer wg.Done()
			errs[i] = s.runSink(ctx, q, kind, rows, cloneLastSent(lastSent))
		}(i, kind, byKind[kind])
	}
	wg.Wait()
	return errors.Join(append(errs, watchErr)...)
}

// cloneLastSent copies lastSent down to its own nested maps, so a copy given
// to one sink's goroutine shares no map value, at any level, with another's.
func cloneLastSent(lastSent map[string]map[string]time.Time) map[string]map[string]time.Time {
	clone := make(map[string]map[string]time.Time, len(lastSent))
	for target, byTemplate := range lastSent {
		inner := make(map[string]time.Time, len(byTemplate))
		for template, at := range byTemplate {
			inner[template] = at
		}
		clone[target] = inner
	}
	return clone
}

// runSink claims and sends one sink's due rows in seq order, one send at a
// time, updating its own per-template last-sent times from the clock when
// each send answered: it never reads or writes another sink's rows or
// times.
func (s *Notifications) runSink(
	ctx context.Context,
	q *store.Queries,
	kind contract.NotificationSink,
	rows []queuedNotification,
	lastSent map[string]map[string]time.Time,
) error {
	notifier := s.notifierFor(kind)
	interval := time.Duration(s.cfg.Notify.PerKindMinIntervalS) * time.Second
	for _, row := range rows {
		if row.payload.Template != contract.NotificationTemplateGateOpened {
			_, nowTime, err := s.canonicalNow()
			if err != nil {
				return err
			}
			if at, ok := lastSent[row.payload.Target][string(row.payload.Template)]; ok && nowTime.Sub(at) < interval {
				continue
			}
		}
		claimTS, _, err := s.canonicalNow()
		if err != nil {
			return err
		}
		claimed, err := s.w.ClaimCommandAttempt(ctx, row.id, row.attempts, claimTS)
		if err != nil {
			return fmt.Errorf("dispatch: claim %s: %w", row.id, err)
		}
		if claimed != 1 {
			continue
		}
		answeredAt, ok, err := s.sendClaimed(ctx, q, notifier, row.id, row.taskID, row.attempts+1, row.payload)
		if err != nil {
			return err
		}
		if ok && row.payload.Template != contract.NotificationTemplateGateOpened {
			if lastSent[row.payload.Target] == nil {
				lastSent[row.payload.Target] = map[string]time.Time{}
			}
			lastSent[row.payload.Target][string(row.payload.Template)] = answeredAt
		}
	}
	return nil
}

// Serve runs every sink's own claim-send-record loop side by side, a second
// apart, until ctx ends: a sink takes up rows queued after its own previous
// read while another sink's send is still pending, so a hung sink holds back
// no other sink's new work. A failed pass is logged, never fatal: the next
// pass or the next daemon tries again.
func (s *Notifications) Serve(ctx context.Context) error {
	var wg sync.WaitGroup
	for _, kind := range sinkKindsServed {
		wg.Add(1)
		go func(kind contract.NotificationSink) {
			defer wg.Done()
			s.serveSink(ctx, kind)
		}(kind)
	}
	wg.Wait()
	return ctx.Err()
}

// serveSink repeatedly claims and sends kind's own due rows, a second apart,
// until ctx ends, never waiting on another sink's send.
func (s *Notifications) serveSink(ctx context.Context, kind contract.NotificationSink) {
	ticker := time.NewTicker(serveInterval)
	defer ticker.Stop()
	for {
		if err := s.onceForSink(ctx, kind); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "notifications_pass_failed", "sink", string(kind), "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// onceForSink claims and sends kind's own due rows, read fresh at this call,
// never another sink's.
func (s *Notifications) onceForSink(ctx context.Context, kind contract.NotificationSink) error {
	q := store.New(s.db)
	var watchErr error
	if kind == contract.NotificationSinkChat {
		watchErr = s.w.WatchChatSignals(ctx)
	}
	queued, lastSent, err := s.due(ctx, q)
	if err != nil {
		return err
	}
	var rows []queuedNotification
	for _, row := range queued {
		if sinkOf(row.payload) == kind {
			rows = append(rows, row)
		}
	}
	return errors.Join(s.runSink(ctx, q, kind, rows, lastSent), watchErr)
}

// sendClaimed renders, sends and records the result of one claimed attempt,
// stamping the command.finished with the clock when the send answered, and
// reports that answer time and whether the send succeeded.
func (s *Notifications) sendClaimed(
	ctx context.Context,
	q *store.Queries,
	notifier Notifier,
	id string,
	taskID sql.NullString,
	attempt int64,
	payload contract.CommandPayloadSendNotification,
) (time.Time, bool, error) {
	var ref string
	var sendErr error
	retired, err := s.retired(ctx, q, payload)
	if err != nil {
		return time.Time{}, false, err
	}
	if notifier == nil || retired {
		// No currently configured sink claims this row's sink (it left the
		// config since the row was queued), or the sink no longer takes it:
		// closed like a refusal, never retried.
		sendErr = &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeRejected}
	} else {
		msg, err := s.render(ctx, q, payload, taskID)
		if err != nil {
			return time.Time{}, false, err
		}
		ref, sendErr = notifier.Send(ctx, msg)
	}
	answerTS, answerTime, err := s.canonicalNow()
	if err != nil {
		return time.Time{}, false, err
	}
	finished := contract.EventPayloadCommandFinished{
		CommandID: contract.UUID(id), Kind: contract.EventPayloadCommandFinishedKindSendNotification,
	}
	if sendErr == nil {
		finished.Ok = true
		finished.Result = contract.NotificationResult{MessageRef: nonEmpty(ref)}
	} else {
		finished.Error = commandErrorOf(sendErr)
	}
	raw, err := json.Marshal(finished)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("dispatch: encode command.finished: %w", err)
	}
	var wirePayload contract.EventRecordPayload
	if err := json.Unmarshal(raw, &wirePayload); err != nil {
		return time.Time{}, false, fmt.Errorf("dispatch: encode command.finished: %w", err)
	}
	causationKind := contract.EventRecordCausationKindCommand
	causationID := contract.UUID(id)
	attemptInt := int(attempt)
	ev := contract.EventRecord{
		Schema: "faro.event.v1", Kind: contract.EventKindCommandFinished, Ts: contract.Timestamp(answerTS),
		Actor: notificationsActor, CausationID: &causationID, CausationKind: &causationKind,
		CausationAttempt: &attemptInt, Payload: wirePayload, TaskID: taskIDOf(taskID),
	}
	if err := s.w.Submit(ctx, ev); err != nil {
		return time.Time{}, false, err
	}
	return answerTime, sendErr == nil, nil
}

// retired reports a chat row that must not go out: one the chat sink does not
// take now (queued before the chat's filter narrowed, as a pending or a
// recovered row after an upgrade), or a
// digest of a day a newer digest has since replaced or the local day has left
// behind. The agent sink's rows are never retired here: it still gets every
// event it is configured for.
func (s *Notifications) retired(ctx context.Context, q *store.Queries, payload contract.CommandPayloadSendNotification) (bool, error) {
	if sinkOf(payload) != contract.NotificationSinkChat {
		return false, nil
	}
	var gate contract.GateKind
	if payload.Template == contract.NotificationTemplateGateOpened {
		opened, err := renderGate(ctx, q, payload.AboutEventID)
		if err != nil {
			return false, err
		}
		gate = opened.g.Kind
	}
	var kind contract.AlertKind
	if payload.Template == contract.NotificationTemplateAlert {
		alert, err := renderAlert(ctx, q, payload.AboutEventID)
		if err != nil {
			return false, err
		}
		kind = alert.Kind
	}
	for _, sink := range notify.Sinks(s.cfg.Notify) {
		if sink.Kind == contract.NotificationSinkChat && !sink.Takes(payload.Template, gate, kind) {
			return true, nil
		}
	}
	if payload.Template != contract.NotificationTemplateDigest {
		return false, nil
	}
	composed, err := composedDigest(ctx, q, payload.AboutEventID)
	if err != nil {
		return false, err
	}
	newest, err := q.LastDigestDay(ctx)
	if err != nil {
		return false, fmt.Errorf("dispatch: last digest day: %w", err)
	}
	if composed.Day < newest {
		return true, nil
	}
	// A digest still unsent after its local day ended is stale: today's own is composed at the slot.
	chat := s.cfg.Notify.ChatSettings()
	if chat == nil {
		return false, nil
	}
	loc, err := time.LoadLocation(chat.Timezone)
	if err != nil {
		return false, fmt.Errorf("dispatch: chat timezone %q: %w", chat.Timezone, err)
	}
	return composed.Day < s.now().In(loc).Format(time.DateOnly), nil
}

// taskIDOf is the command's task_id, carried onto its command.finished so a
// gate notification's attempts, outcomes and retries stay in the task's
// history.
func taskIDOf(id sql.NullString) *contract.UUID {
	if !id.Valid {
		return nil
	}
	u := contract.UUID(id.String)
	return &u
}

// nonEmpty is the adapter's message reference, null when it gives none.
func nonEmpty(ref string) *string {
	if ref == "" {
		return nil
	}
	return &ref
}

// commandErrorOf maps a Notifier's answer to the command.finished error: a
// *notify.Failure names its own code, a context deadline is a timeout,
// anything else internal with no detail to keep an adapter's own wording out
// of the stored event.
func commandErrorOf(err error) *contract.EventPayloadCommandFinishedError {
	var failure *notify.Failure
	switch {
	case errors.As(err, &failure):
		return &contract.EventPayloadCommandFinishedError{
			Code: failure.Code, Detail: label(failure.Detail), Retryable: failure.Code != contract.EventPayloadCommandFinishedErrorCodeRejected,
		}
	case errors.Is(err, context.DeadlineExceeded):
		return &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeTimeout, Retryable: true}
	default:
		return &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeInternal, Retryable: true}
	}
}

func label(s string) *contract.Label {
	if s == "" {
		return nil
	}
	l := contract.Label(s)
	return &l
}

// render reads the fresh facts a template's message needs and renders it
// through notify's pure functions.
func (s *Notifications) render(
	ctx context.Context, q *store.Queries, payload contract.CommandPayloadSendNotification, taskID sql.NullString,
) (notify.Message, error) {
	msg := notify.Message{ID: payload.NotificationID, Target: payload.Target, Kind: payload.Template}
	switch payload.Template {
	case contract.NotificationTemplateGateOpened:
		gate, err := renderGate(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderGateOpened(gate.g)
		msg.TaskID, msg.GateID, msg.Seq = &gate.taskID, &gate.g.ID, &gate.seq
	case contract.NotificationTemplateAlert:
		alert, err := renderAlert(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderAlert(alert)
	case contract.NotificationTemplateBrokerEvent:
		event, err := renderBrokerEvent(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderBrokerEvent(event)
	case contract.NotificationTemplateSwitchExpired:
		expired, err := renderSwitchExpired(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderSwitchExpired(expired)
	case contract.NotificationTemplateHalt:
		halt, err := renderHalt(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderHalt(halt)
	case contract.NotificationTemplateDigest:
		composed, err := composedDigest(ctx, q, payload.AboutEventID)
		if err != nil {
			return notify.Message{}, err
		}
		// The digest is its text alone: no title line above it.
		msg.Body = composed.Text
	case contract.NotificationTemplateTaskEnded:
		if !taskID.Valid {
			return notify.Message{}, fmt.Errorf("dispatch: task_ended notification without a task")
		}
		ended, err := renderTaskEnd(ctx, q, taskID.String)
		if err != nil {
			return notify.Message{}, err
		}
		msg.Title, msg.Body = notify.RenderTaskEnded(notify.TaskEnded{TaskID: contract.UUID(taskID.String), Seq: ended.seq, End: ended.end})
		id, seq := contract.UUID(taskID.String), ended.seq
		msg.TaskID, msg.Seq, msg.TaskEnd = &id, &seq, &ended.end
	default:
		return notify.Message{}, fmt.Errorf("dispatch: unknown notification template %q", payload.Template)
	}
	if msg.TaskID != nil {
		ref, err := q.TaskNotifyRef(ctx, string(*msg.TaskID))
		if err != nil {
			return notify.Message{}, fmt.Errorf("dispatch: notify_ref of task %s: %w", *msg.TaskID, err)
		}
		if ref != "" {
			msg.NotifyRef = (*contract.NotifyRef)(&ref)
		}
	}
	return msg, nil
}

type gateMessage struct {
	g      notify.Gate
	taskID contract.UUID
	seq    contract.Seq
}

func renderGate(ctx context.Context, q *store.Queries, eventID contract.UUID) (gateMessage, error) {
	row, err := q.NotificationGate(ctx, string(eventID))
	if err != nil {
		return gateMessage{}, fmt.Errorf("dispatch: notification gate of %s: %w", eventID, err)
	}
	var options []contract.Option
	if err := json.Unmarshal([]byte(row.OptionsJson), &options); err != nil {
		return gateMessage{}, fmt.Errorf("dispatch: gate %s options: %w", row.ID, err)
	}
	var gateContext contract.Context
	if err := json.Unmarshal([]byte(row.ContextJson), &gateContext); err != nil {
		return gateMessage{}, fmt.Errorf("dispatch: gate %s context: %w", row.ID, err)
	}
	return gateMessage{
		g: notify.Gate{
			ID: contract.UUID(row.ID), TaskTitle: row.TaskTitle, Stage: contract.Key(row.Stage),
			Kind: contract.GateKind(row.Kind), Question: row.Question, Options: options,
			DefaultOption: contract.Key(row.DefaultOption), FailureClass: gateContext.FailureClass, Source: gateContext.Source,
		},
		taskID: contract.UUID(row.TaskID),
		seq:    contract.Seq(row.TaskSeq),
	}, nil
}

// taskEndMessage is the task-end facts renderTaskEnd reads fresh.
type taskEndMessage struct {
	seq contract.Seq
	end contract.TaskEnd
}

// renderTaskEnd reads the task's row, the failure class of its last ended
// stage run when that run failed, and the summed cost its invocations
// reported.
func renderTaskEnd(ctx context.Context, q *store.Queries, taskID string) (taskEndMessage, error) {
	row, err := q.NotificationTaskEnd(ctx, taskID)
	if err != nil {
		return taskEndMessage{}, fmt.Errorf("dispatch: notification task end of %s: %w", taskID, err)
	}
	var outcome contract.Outcome
	if row.OutcomeJson.Valid {
		if err := json.Unmarshal([]byte(row.OutcomeJson.String), &outcome); err != nil {
			return taskEndMessage{}, fmt.Errorf("dispatch: task %s outcome: %w", taskID, err)
		}
	}
	var failureClass *contract.FailureClass
	if row.FailureClass.Valid {
		class := contract.FailureClass(row.FailureClass.String)
		failureClass = &class
	}
	duration, err := taskDuration(row.CreatedAt, row.ClosedAt)
	if err != nil {
		return taskEndMessage{}, fmt.Errorf("dispatch: task %s duration: %w", taskID, err)
	}
	costs, err := q.TaskInvocationCosts(ctx, taskID)
	if err != nil {
		return taskEndMessage{}, fmt.Errorf("dispatch: task %s invocation costs: %w", taskID, err)
	}
	cost, err := sumCostUSD(costs)
	if err != nil {
		return taskEndMessage{}, fmt.Errorf("dispatch: task %s summed cost: %w", taskID, err)
	}
	return taskEndMessage{
		seq: contract.Seq(row.Seq),
		end: contract.TaskEnd{
			Title: row.Title, WorkType: contract.Key(row.WorkType), Outcome: outcome,
			FailureClass: failureClass, CostUSD: cost, DurationS: duration,
		},
	}, nil
}

// taskDuration is the whole seconds from created to closed, both Faro's
// fixed 30-char canonical timestamp.
func taskDuration(created string, closed sql.NullString) (int, error) {
	if !closed.Valid {
		return 0, fmt.Errorf("a task_ended notification of a task with no closed_at")
	}
	const layout = "2006-01-02T15:04:05.000000000Z"
	from, err := time.Parse(layout, created)
	if err != nil {
		return 0, err
	}
	to, err := time.Parse(layout, closed.String)
	if err != nil {
		return 0, err
	}
	return int(to.Sub(from) / time.Second), nil
}

func renderAlert(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.Alert, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.Alert{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	switch {
	case contract.EventKind(event.Kind) == contract.EventKindAlertRaised:
		var raised contract.EventPayloadAlertRaised
		if err := json.Unmarshal([]byte(event.PayloadJson), &raised); err != nil {
			return notify.Alert{}, fmt.Errorf("dispatch: alert.raised %s: %w", eventID, err)
		}
		alert := notify.Alert{Kind: raised.Kind, Subject: raised.Subject, Severity: raised.Severity}
		if raised.Detail != nil {
			alert.Detail = *raised.Detail
		}
		return alert, nil
	case contract.EventKind(event.Kind) == contract.EventKindAlertCleared:
		var cleared contract.EventPayloadAlertCleared
		if err := json.Unmarshal([]byte(event.PayloadJson), &cleared); err != nil {
			return notify.Alert{}, fmt.Errorf("dispatch: alert.cleared %s: %w", eventID, err)
		}
		alert, err := q.AlertByID(ctx, string(cleared.AlertID))
		if err != nil {
			return notify.Alert{}, fmt.Errorf("dispatch: alert %s: %w", cleared.AlertID, err)
		}
		return notify.Alert{
			Kind: contract.AlertKind(alert.Kind), Subject: alert.Subject,
			Severity: contract.EventPayloadAlertRaisedSeverity(alert.Severity), Cleared: true,
		}, nil
	default:
		return notify.Alert{}, fmt.Errorf("dispatch: notification event %s is %s, not an alert", eventID, event.Kind)
	}
}

func renderBrokerEvent(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.BrokerEvent, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.BrokerEvent{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	var imported contract.EventPayloadBrokerEventImported
	if err := json.Unmarshal([]byte(event.PayloadJson), &imported); err != nil {
		return notify.BrokerEvent{}, fmt.Errorf("dispatch: broker.event_imported %s: %w", eventID, err)
	}
	return notify.BrokerEvent{HostID: imported.Event.HostID, Severity: imported.Event.Severity}, nil
}

func renderSwitchExpired(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.SwitchExpired, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.SwitchExpired{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	var set contract.EventPayloadSwitchSet
	if err := json.Unmarshal([]byte(event.PayloadJson), &set); err != nil {
		return notify.SwitchExpired{}, fmt.Errorf("dispatch: switch.set %s: %w", eventID, err)
	}
	return notify.SwitchExpired{Kind: set.Kind}, nil
}

func renderHalt(ctx context.Context, q *store.Queries, eventID contract.UUID) (notify.Halt, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return notify.Halt{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	var set contract.EventPayloadSwitchSet
	if err := json.Unmarshal([]byte(event.PayloadJson), &set); err != nil {
		return notify.Halt{}, fmt.Errorf("dispatch: switch.set %s: %w", eventID, err)
	}
	return notify.Halt{On: set.Value != nil && *set.Value == 2, Actor: event.ActorID, Reason: string(set.Reason)}, nil
}

func composedDigest(ctx context.Context, q *store.Queries, eventID contract.UUID) (contract.EventPayloadDigestComposed, error) {
	event, err := q.NotificationEvent(ctx, string(eventID))
	if err != nil {
		return contract.EventPayloadDigestComposed{}, fmt.Errorf("dispatch: notification event %s: %w", eventID, err)
	}
	var composed contract.EventPayloadDigestComposed
	if err := json.Unmarshal([]byte(event.PayloadJson), &composed); err != nil {
		return contract.EventPayloadDigestComposed{}, fmt.Errorf("dispatch: digest.composed %s: %w", eventID, err)
	}
	return composed, nil
}
